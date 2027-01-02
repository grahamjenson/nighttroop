package startup

//go:generate go run ./gen/docs

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/getsentry/sentry-go"
	"gopkg.in/yaml.v3"

	"nighttroop.t1d.nz/background"
	"nighttroop.t1d.nz/data/db"
	"nighttroop.t1d.nz/data/replica"
	"nighttroop.t1d.nz/data/sql/controldb"
	"nighttroop.t1d.nz/data/sql/sqltiming"
	"nighttroop.t1d.nz/server"
	"nighttroop.t1d.nz/utils/aslog"
	"nighttroop.t1d.nz/utils/config"
	"nighttroop.t1d.nz/utils/metrics"
	"nighttroop.t1d.nz/utils/page"
	"nighttroop.t1d.nz/utils/s3utils"
	"nighttroop.t1d.nz/utils/usage"
)

//go:embed lifecycle.yml
var lifecycleYML []byte

// Step is one step of a start or a stop, or one thing a started server waits for, as lifecycle.yml has it
type Step struct {
	Step, Event, Log, Does, When, Exit string
}

// Lifecycle is the order in which the server starts, what it then waits for, and the order in which it stops
type Lifecycle struct {
	Start, Until, Stop []Step
}

// Life is lifecycle.yml. The server does not start if a step of it has no Go func, or a Go func no step.
var Life = mustLoadLifecycle()

func mustLoadLifecycle() (life Lifecycle) {
	if err := yaml.Unmarshal(lifecycleYML, &life); err != nil {
		panic(fmt.Sprintf("lifecycle.yml: %v", err))
	}
	named := func(steps []Step) []string {
		names := make([]string, len(steps))
		for i, step := range steps {
			if names[i] = step.Step + step.Event; step.Does == "" || (step.When != "" && step.When != "started" && step.When != "always") {
				panic(fmt.Sprintf("lifecycle.yml: %q needs `does`, and a `when` of started or always", names[i]))
			}
		}
		return slices.Sorted(slices.Values(names))
	}
	for part, funcs := range map[string][]string{"start": slices.Sorted(maps.Keys(starts)), "until": slices.Sorted(maps.Keys(untils)), "stop": slices.Sorted(maps.Keys(stops))} {
		steps := map[string][]Step{"start": life.Start, "until": life.Until, "stop": life.Stop}[part]
		if names := named(steps); !slices.Equal(names, funcs) {
			panic(fmt.Sprintf("lifecycle.yml: %s has the steps %v, and lifecycle.go the funcs %v", part, names, funcs))
		}
	}
	return life
}

// run is one run of the server: what each step of its start makes, for the steps after it and for its stop
type run struct {
	ctx         context.Context
	stopSignals context.CancelFunc
	config      *config.ServerConfig
	admin       page.Func
	starting    *startingHandler
	http        *http.Server
	metrics     *http.Server
	serveErr    <-chan error
	s3          *s3utils.S3Client
	// restart is closed when S3 works again after a start without it
	restart   <-chan struct{}
	control   *replica.Replica
	controlDB *db.ControlDB
	jobs      *background.BackGroundManager
	started   bool
	// err is why the run ended, for the page
	err error
}

// starts, untils and stops are the Go func of each step of lifecycle.yml, by its name
var (
	starts = map[string]func(*run) error{
		"settings": (*run).readSettings, "listen": (*run).listen, "s3": (*run).startS3, "disk": (*run).makeRoom,
		"restore_control": (*run).restoreControl, "open_dbs": (*run).openDBs, "prepare": (*run).prepare,
		"accept": (*run).accept, "jobs": (*run).startJobs,
	}
	// An until func waits for its event, and is the error the server then exits with
	untils = map[string]func(*run) error{
		"signal": func(r *run) error { <-r.ctx.Done(); return nil },
		"http_failed": func(r *run) error {
			// A server that cannot serve stops as a signal stops it, with a last backup, rather than exiting at once
			// while the background jobs run and before Sentry has its error
			return fmt.Errorf("cannot serve HTTP: %w", <-r.serveErr)
		},
		"s3_lock_lost": func(r *run) error {
			<-r.s3.Lost()
			r.control.Abandon()
			return errors.New("another server took this server's S3 lock, so the server restarts and waits for the lock")
		},
		"s3_back": func(r *run) error { <-r.restart; return errRestartWithS3 },
	}
	stops = map[string]func(*run){
		"http": (*run).stopHTTP, "refused_requests": func(*run) { aslog.RefusedRequests.Flush(context.Background()) },
		"jobs": func(r *run) { r.jobs.Stop() },
		"final_backup": func(r *run) {
			r.jobs.BackupSiteJobManager.BackupToS3(aslog.NewJob(context.Background(), "FinalBackup"))
		},
		"dbs":     func(r *run) { r.controlDB.Close() },
		"s3_lock": (*run).unlockS3, "ports": (*run).closePorts,
		// A server that does not start, or stops with an error, has no sites up and restarts in a loop, so the admin
		// is paged: before Sentry is flushed, as a page is logged as an error too
		"page": func(r *run) { pageFailure(r.admin, r.started, r.err) },
		// Events are sent in the background, so wait for them on the way out: otherwise the errors of a failed start
		// or of the final backup are lost
		"sentry": func(*run) { sentry.Flush(2 * time.Second) },
	}
)

// Run starts the server, step by step as lifecycle.yml's start has them, serves until one of its until events, then
// stops as its stop has it
func Run() error {
	r := &run{}
	r.err = r.start(Life.Start, starts)
	if r.started = r.err == nil; r.started {
		first := make(chan error, len(Life.Until))
		for _, event := range Life.Until {
			go func() { first <- untils[event.Event](r) }()
		}
		r.err = <-first
	}
	r.stop(Life.Stop, stops)
	return r.err
}

// start does each step in order, and stops at the first that fails. It logs each as it begins (startSteps).
func (r *run) start(steps []Step, funcs map[string]func(*run) error) error {
	log := &startSteps{name: steps[0].Log, at: time.Now()}
	for i, step := range steps {
		if i > 0 {
			log.next(step.Log)
		}
		if err := funcs[step.Step](r); err != nil {
			return err
		}
	}
	log.next("")
	return nil
}

// stop does each step in order: all of them after a start, and only the `always` steps after a start that failed
func (r *run) stop(steps []Step, funcs map[string]func(*run)) {
	for _, step := range steps {
		if r.started || step.When == "always" {
			slog.Info("Stop step", "step", step.Step)
			funcs[step.Step](r)
		}
	}
}

func (r *run) readSettings() (err error) {
	r.admin = func(context.Context, page.Level, string, ...any) {}
	if r.config, err = config.NewServerConfig(); err != nil {
		return fmt.Errorf("cannot create server config: %w", err)
	}
	setupSentry(r.config)
	r.admin = page.New(r.config.PagerDutyRoutingKey, r.config.PagerDutyEventsURL, r.config.HostName).Admin
	sqltiming.SetSlowThreshold(time.Duration(r.config.SlowQueryMS) * time.Millisecond)
	sqltiming.SetSamplePercent(r.config.QuerySamplePercent)
	r.ctx, r.stopSignals = signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	return nil
}

// listen is before the slow steps of a start, so a port in use fails at once and each request is answered "starting"
// (503) until the server can serve it, rather than refused or left to hang
func (r *run) listen() (err error) {
	r.starting = &startingHandler{}
	r.http = setupHTTP(r.config, r.starting)
	if r.serveErr, err = serve(r.http); err != nil {
		return fmt.Errorf("cannot serve HTTP: %w", err)
	}
	// The metrics, on a port of their own, which only the server's private network, as Fly.io's Prometheus, should reach
	if r.config.MetricsPort != 0 {
		r.metrics = newHTTPServer(fmt.Sprintf(":%d", r.config.MetricsPort), metrics.Handler())
		if _, err := serve(r.metrics); err != nil {
			return fmt.Errorf("cannot serve metrics: %w", err)
		}
	}
	return nil
}

// startS3: S3 is off without S3_URL; with it, the server only starts once S3 works
func (r *run) startS3() (err error) {
	r.s3 = s3utils.NewS3Client(r.config)
	if r.restart, err = startS3(r.ctx, r.s3.Start, controldb.GetPath(r.config), r.s3.LockWhenWorking, r.admin); err != nil {
		return err
	}
	r.config.Status.S3Down = r.restart != nil
	return nil
}

// makeRoom is before anything is restored or opened, as none of it works on a full disk
func (r *run) makeRoom() error {
	if err := makeRoom(r.config, r.admin, func() (float64, bool) {
		used, total, ok := usage.Disk(r.config.DataDir)
		return total - used, ok
	}); err != nil {
		return err
	}
	if err := ValidateServer(); err != nil {
		return fmt.Errorf("server validation failed: %w", err)
	}
	return nil
}

func (r *run) restoreControl() error {
	r.control = replica.New(r.config, r.s3)
	if err := restoreFromS3(r.ctx, r.config, r.control, r.admin); err != nil {
		return err
	}
	if !r.config.Status.S3Working {
		r.control = nil // as restoreFromS3 turned S3 off
	}
	return restoreUnopened(r.ctx, r.config, r.control, r.admin)
}

func (r *run) openDBs() (err error) {
	if r.controlDB, err = openControlDB(r.ctx, r.config); err != nil {
		return err
	}
	// A server whose lock another took stops replicating at once, as the replica is that server's now
	go func() {
		<-r.s3.Lost()
		r.control.Abandon()
	}()
	return nil
}

func (r *run) prepare() error {
	return prepareControlDB(r.ctx, r.config, r.s3, r.control, r.admin, r.controlDB)
}

func (r *run) accept() error {
	r.jobs = background.NewBackGroundManager(r.controlDB, r.config, r.s3)
	fmt.Printf("Serving HTTP on port %d\n", r.config.HostPort)
	r.starting.ready(server.WithCrossOriginProtection(server.GetMainHandler(r.controlDB, r.config)))
	return nil
}

// startJobs is the last step of a start: no start that fails has run a job, which could have written to a site DB
func (r *run) startJobs() error {
	r.jobs.Start()
	return nil
}

func (r *run) stopHTTP() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.http.Shutdown(ctx); err != nil {
		slog.Error("HTTP server Shutdown Error", "err", err)
	}
}

// unlockS3 is after the last backup, so only then may another server back up to the bucket
func (r *run) unlockS3() {
	if r.s3 != nil {
		r.s3.Unlock()
	}
}

func (r *run) closePorts() {
	for _, port := range []*http.Server{r.metrics, r.http} {
		if port != nil {
			port.Close()
		}
	}
	if r.stopSignals != nil {
		r.stopSignals()
	}
}
