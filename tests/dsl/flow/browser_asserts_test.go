package flow

import (
	imagecolor "image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mxschmitt/playwright-go"
	"github.com/stretchr/testify/require"
)

// The page shows its heading half a second after it loads, as a page swapped in after a login does
const latePage = `<html><body><script>
setTimeout(() => { document.body.innerHTML = '<h1 id="late">Nighttroop</h1>' }, 500)
</script></body></html>`

func TestVisibleAssertsWaitForThePage(t *testing.T) {
	pw, err := playwright.Run()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pw.Stop() })
	browser, err := pw.Chromium.Launch()
	require.NoError(t, err)
	t.Cleanup(func() { _ = browser.Close() })

	tests := []struct {
		name   string
		assert interface {
			Execute(*testing.T, map[string]any, playwright.Page, []playwright.Response) error
		}
	}{
		{"ASSERT_VISIBLE id", &AssertVisible{Locator: "#late"}},
		{"ASSERT_VISIBLE text", &AssertVisible{Locator: `"Nighttroop"`}},
		{"ASSERT_TEXT_VISIBLE", &AssertTextVisible{Text: "Nighttroop"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			page, err := browser.NewPage()
			require.NoError(t, err)
			require.NoError(t, page.SetContent(latePage))
			require.NoError(t, test.assert.Execute(t, map[string]any{}, page, nil))
		})
	}
}

// The heading and the input keep their first text until half a second after the page loads, as an element does until
// the HTMX swap after a click changes it
const changingTextPage = `<html><body><h1 id="title">Loading</h1><input id="typed" value="attribute">
<script>setTimeout(() => { document.getElementById("title").innerText = "Nighttroop"
	document.getElementById("typed").value = "shown" }, 500)</script>
</body></html>`

// ASSERT_TEXT_EQUALS waits for the text it expects, and does not fail on the text from before the page changed
func TestTextEqualsWaitsForTheText(t *testing.T) {
	pw, err := playwright.Run()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pw.Stop() })
	browser, err := pw.Chromium.Launch()
	require.NoError(t, err)
	t.Cleanup(func() { _ = browser.Close() })

	for _, assert := range []*AssertTextEquals{{Locator: "#title", Text: "Nighttroop"}, {Locator: "#typed", Text: "shown"}} {
		t.Run(assert.Locator, func(t *testing.T) {
			page, err := browser.NewPage()
			require.NoError(t, err)
			require.NoError(t, page.SetContent(changingTextPage))
			require.NoError(t, assert.Execute(t, map[string]any{}, page, nil))
		})
	}
}

// The page moves to /next half a second after it loads, as one does after a click goes to the next page
const movingPage = `<html><body><script>
setTimeout(() => { history.pushState({}, '', '/next') }, 500)
</script></body></html>`

func TestPathAssertWaitsForThePage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(movingPage))
	}))
	t.Cleanup(server.Close)
	pw, err := playwright.Run()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pw.Stop() })
	browser, err := pw.Chromium.Launch()
	require.NoError(t, err)
	t.Cleanup(func() { _ = browser.Close() })

	page, err := browser.NewPage()
	require.NoError(t, err)
	_, err = page.Goto(server.URL + "/first")
	require.NoError(t, err)
	require.NoError(t, (&AssertPath{URLPath: "/next"}).Execute(t, map[string]any{}, page, nil))
}

// The first "Settings" is in a closed menu, and the second is shown, as on a page with a settings menu, and a toast
// covers the button for half a second, as one does after a save
const hiddenFirstPage = `<html><body>
<nav hidden><a>Settings</a></nav>
<h1>Settings</h1>
<button id="save" style="position: absolute; top: 0">Save</button>
<div id="toast" style="position: absolute; top: 0; width: 200px; height: 50px; background: white">Saved</div>
<script>setTimeout(() => document.getElementById("toast").remove(), 500)</script>
</body></html>`

// A visible match is found as soon as it is shown, without waiting for the hidden one before it, and a covered element
// is waited for until it is uncovered
func TestVisibleAssertsWaitOnlyAsLongAsNeeded(t *testing.T) {
	pw, err := playwright.Run()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pw.Stop() })
	browser, err := pw.Chromium.Launch()
	require.NoError(t, err)
	t.Cleanup(func() { _ = browser.Close() })

	page, err := browser.NewPage()
	require.NoError(t, err)
	require.NoError(t, page.SetContent(hiddenFirstPage))
	start := time.Now()
	require.NoError(t, (&AssertTextVisible{Text: "Settings"}).Execute(t, map[string]any{}, page, nil))
	require.Less(t, time.Since(start), time.Second)
	require.NoError(t, (&AssertVisible{Locator: "#save"}).Execute(t, map[string]any{}, page, nil))
}

// Two rows match until half a second after the page loads, when they are swapped out, as a filter's HTMX swap removes
// the rows it leaves out
const swappedRowsPage = `<html><body><table id="events"><tr><td>Site created</td></tr><tr><td>Site created</td></tr></table>
<script>setTimeout(() => { document.getElementById("events").innerHTML = '<tr><td>Sync turned off</td></tr>' }, 500)</script>
</body></html>`

// ASSERT_NOT_VISIBLE waits for every match to go, not refusing a locator that finds several before the swap
func TestNotVisibleWaitsForEveryMatchToGo(t *testing.T) {
	pw, err := playwright.Run()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pw.Stop() })
	browser, err := pw.Chromium.Launch()
	require.NoError(t, err)
	t.Cleanup(func() { _ = browser.Close() })

	page, err := browser.NewPage()
	require.NoError(t, err)
	require.NoError(t, page.SetContent(swappedRowsPage))
	// Both rows are shown before the swap, so the assert finds several, as a strict WaitFor refused at once
	rows, err := page.Locator("#events >> text=Site created").Count()
	require.NoError(t, err)
	require.Equal(t, 2, rows)
	require.NoError(t, (&AssertNotVisible{Locator: "#events >> text=Site created"}).Execute(t, map[string]any{}, page, nil))
	// It passed by waiting for the swap, not by finding nothing before it
	swapped, err := page.Locator("#events >> text=Sync turned off").IsVisible()
	require.NoError(t, err)
	require.True(t, swapped)
}

// The page shows its heading, a select and an input showing a value other than its attribute a second and a half after
// it loads: longer than the 1s default timeout the BDD tests set, as a busy CI runner can take to answer even for an
// element already on the page
const slowPage = `<html><body><script>
setTimeout(() => { document.body.innerHTML = '<h1 id="slow">Nighttroop</h1>' +
	'<select id="pick"><option value="a">A</option><option value="b">B</option></select>' +
	'<input id="typed" value="attribute">'; document.getElementById("typed").value = "shown" }, 1500)
</script></body></html>`

// An assert or action reading an element waits as long as one finding it, not the browser's 1s default, so a slow
// runner does not fail it
func TestReadsWaitPastTheDefaultTimeout(t *testing.T) {
	pw, err := playwright.Run()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pw.Stop() })
	browser, err := pw.Chromium.Launch()
	require.NoError(t, err)
	t.Cleanup(func() { _ = browser.Close() })

	tests := []struct {
		name string
		run  func(t *testing.T, page playwright.Page) error
	}{
		{"ASSERT_TEXT_EQUALS", func(t *testing.T, page playwright.Page) error {
			return (&AssertTextEquals{Locator: "#slow", Text: "Nighttroop"}).Execute(t, map[string]any{}, page, nil)
		}},
		// An input's text is the value it shows, not its attribute
		{"ASSERT_TEXT_EQUALS an input", func(t *testing.T, page playwright.Page) error {
			return (&AssertTextEquals{Locator: "#typed", Text: "shown"}).Execute(t, map[string]any{}, page, nil)
		}},
		{"SAVE_TEXT", func(t *testing.T, page playwright.Page) error {
			ctx := map[string]any{}
			_, err := (&SaveText{Locator: "#slow", Key: "heading"}).Execute(t, page, ctx)
			require.Equal(t, "Nighttroop", ctx["heading"])
			return err
		}},
		// A select is picked from rather than typed into, which needs its tag read in time
		{"INPUT a select", func(t *testing.T, page playwright.Page) error {
			if _, err := (&Input{Locator: "#pick", Value: "b"}).Execute(t, page, map[string]any{}); err != nil {
				return err
			}
			value, err := page.Locator("#pick").InputValue()
			require.Equal(t, "b", value)
			return err
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			page, err := browser.NewPage()
			require.NoError(t, err)
			page.SetDefaultTimeout(1000)
			require.NoError(t, page.SetContent(slowPage))
			require.NoError(t, test.run(t, page))
		})
	}
}

// ASSERT_FITS finds a page wider or taller than its window, and a button pushed past the window's left edge, which the
// page cannot scroll to, but not one in a box that scrolls sideways
func TestFitsFindsWhatIsCutOff(t *testing.T) {
	pw, err := playwright.Run()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pw.Stop() })
	browser, err := pw.Chromium.Launch()
	require.NoError(t, err)
	t.Cleanup(func() { _ = browser.Close() })

	buttons := `<div style="display:flex;justify-content:flex-end"><button id="first" style="flex:none;width:300px">First</button>` +
		`<button style="flex:none;width:300px">Second</button></div>`
	tests := []struct {
		name string
		body string
		want string
	}{
		{name: "fits", body: `<p>Nighttroop</p>`, want: ""},
		{name: "too wide", body: `<div style="width:500px">Nighttroop</div>`, want: "the page is 500x400 in a 400x400 window"},
		{name: "pushed past the left", body: buttons, want: "#first is cut off 200px past the left of the window"},
		{name: "in a box that scrolls", body: `<div style="overflow-x:auto">` + buttons + `</div>`, want: ""},
		{name: "wrapped", body: strings.Replace(buttons, "display:flex;", "display:flex;flex-wrap:wrap;", 1), want: ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			page, err := browser.NewPage(playwright.BrowserNewPageOptions{Viewport: &playwright.Size{Width: 400, Height: 400}})
			require.NoError(t, err)
			require.NoError(t, page.SetContent(`<html><body style="margin:0">`+test.body+`</body></html>`))
			cut, err := page.Evaluate(fitsScript)
			require.NoError(t, err)
			require.Equal(t, test.want, cut)
		})
	}
}

// The runner records a promise a page rejects with nothing to catch it, as the browser's console shows it, for
// ASSERT_NO_PAGE_ERRORS, and the assert passes on a page that threw nothing
func TestPageErrorsAreRecorded(t *testing.T) {
	pw, err := playwright.Run()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pw.Stop() })
	browser, err := pw.Chromium.Launch()
	require.NoError(t, err)
	t.Cleanup(func() { _ = browser.Close() })

	runner, ctx := &Runner{}, map[string]any{}
	quiet, err := browser.NewPage()
	require.NoError(t, err)
	runner.watch(quiet, ctx)
	require.NoError(t, quiet.SetContent(`<html><body><p>Nothing thrown</p></body></html>`))
	require.NoError(t, (&AssertNoPageErrors{}).Execute(t, ctx, quiet, nil))

	rejecting, err := browser.NewPage()
	require.NoError(t, err)
	runner.watch(rejecting, ctx)
	require.NoError(t, rejecting.SetContent(`<html><body><script>Promise.reject(new Error("BodyStreamBuffer was aborted"))</script></body></html>`))
	require.Eventually(t, func() bool {
		errors := ctx[pageErrorsKey].(*pageErrors)
		errors.Lock()
		defer errors.Unlock()
		return len(errors.thrown[rejecting]) == 1 && strings.Contains(errors.thrown[rejecting][0], "BodyStreamBuffer was aborted")
	}, 2*time.Second, 50*time.Millisecond)
	// Each page's errors are its own
	require.NoError(t, (&AssertNoPageErrors{}).Execute(t, ctx, quiet, nil))
}

// A page's status is its own, not that of a script it loads, which the browser's cache can answer 304
func TestStatusAssertChecksThePageNotItsScripts(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/script.js" {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write([]byte(`<html><body><script src="/script.js"></script><h1>Nighttroop</h1></body></html>`))
	}))
	t.Cleanup(server.Close)
	pw, err := playwright.Run()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pw.Stop() })
	browser, err := pw.Chromium.Launch()
	require.NoError(t, err)
	t.Cleanup(func() { _ = browser.Close() })

	page, err := browser.NewPage()
	require.NoError(t, err)
	var resps []playwright.Response
	page.On("response", func(resp playwright.Response) { resps = append(resps, resp) })
	_, err = page.Goto(server.URL, playwright.PageGotoOptions{WaitUntil: playwright.WaitUntilStateNetworkidle})
	require.NoError(t, err)
	notModified := false
	for _, resp := range resps {
		notModified = notModified || resp.Status() == http.StatusNotModified
	}
	require.True(t, notModified, "the script is answered 304")
	require.NoError(t, (&BrowserAssertStatus{Code: http.StatusOK}).Execute(t, map[string]any{}, page, resps))
}

// A CLICK with an ASSERT_STATUS waits for the response of its htmx request, not for the first response of any kind:
// an image the click loads is answered first, and is not a response ASSERT_STATUS checks
func TestClickWaitsForItsStatusResponseAfterAnImage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pixel.png":
			w.Header().Set("Content-Type", "image/png")
		case "/slow":
			// Longer than the wait every action has, as a request to a busy server takes
			time.Sleep(400 * time.Millisecond)
		default:
			_, _ = w.Write([]byte(`<html><body><button id="save" onclick="new Image().src='/pixel.png'; fetch('/slow')">Save</button></body></html>`))
		}
	}))
	t.Cleanup(server.Close)
	pw, err := playwright.Run()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pw.Stop() })
	browser, err := pw.Chromium.Launch()
	require.NoError(t, err)
	t.Cleanup(func() { _ = browser.Close() })

	page, err := browser.NewPage()
	require.NoError(t, err)
	_, err = page.Goto(server.URL, playwright.PageGotoOptions{WaitUntil: playwright.WaitUntilStateNetworkidle})
	require.NoError(t, err)
	click := &Click{Locator: "#save", Asserts: []BrowserAssert{&BrowserAssertStatus{Code: http.StatusOK}}}
	_, err = click.Execute(t, page, map[string]any{})
	require.NoError(t, err)
}

// An input typed into a key at a time takes as long as its keys do, however many there are: actionWait is for the
// input to be ready, not for typing, which a busy runner can take longer than actionWait to do for a long value
func TestInputTypesALongValueOnASlowRunner(t *testing.T) {
	pw, err := playwright.Run()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pw.Stop() })
	browser, err := pw.Chromium.Launch()
	require.NoError(t, err)
	t.Cleanup(func() { _ = browser.Close() })

	page, err := browser.NewPage()
	require.NoError(t, err)
	page.SetDefaultTimeout(1000)
	require.NoError(t, page.SetContent(`<html><body><input id="notes"></body></html>`))
	// A slow CPU, as a runner busy with every package's tests is, so typing the value takes longer than actionWait
	session, err := page.Context().NewCDPSession(page)
	require.NoError(t, err)
	_, err = session.Send("Emulation.setCPUThrottlingRate", map[string]any{"rate": 10})
	require.NoError(t, err)

	value := strings.Repeat("a", 1100)
	start := time.Now()
	_, err = (&Input{Locator: "#notes", Value: value}).Execute(t, page, map[string]any{})
	t.Logf("typed %d keys in %v", len(value), time.Since(start))
	require.NoError(t, err)
	typed, err := page.Locator("#notes").InputValue()
	require.NoError(t, err)
	require.Equal(t, value, typed)
}

// A page left scrolled down is drawn from its top, its sticky header at the top and not across its middle, and is
// scrolled back to where it was after
func TestScreenshotIsTakenFromThePagesTop(t *testing.T) {
	pw, err := playwright.Run()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pw.Stop() })
	browser, err := pw.Chromium.Launch()
	require.NoError(t, err)
	t.Cleanup(func() { _ = browser.Close() })
	defer func(old string) { ScreenshotDir = old }(ScreenshotDir)
	ScreenshotDir = t.TempDir()

	page, err := browser.NewPage(playwright.BrowserNewPageOptions{Viewport: &playwright.Size{Width: 400, Height: 300}})
	require.NoError(t, err)
	require.NoError(t, page.SetContent(`<html><body style="margin:0;background:#fff">
<div style="position:sticky;top:0;height:40px;background:#f00"></div><div style="height:1200px"></div></body></html>`))
	_, err = page.Evaluate("window.scrollTo(0, 600)")
	require.NoError(t, err)

	path, err := ScreenshotPage(page, "shots", "site/page.bdd", "page")
	require.NoError(t, err)
	file, err := os.Open(path)
	require.NoError(t, err)
	defer file.Close()
	shot, err := png.Decode(file)
	require.NoError(t, err)
	red, white := imagecolor.RGBA{R: 255, A: 255}, imagecolor.RGBA{R: 255, G: 255, B: 255, A: 255}
	require.Equal(t, red, imagecolor.RGBAModel.Convert(shot.At(200, 20)), "the header is at the top")
	require.Equal(t, white, imagecolor.RGBAModel.Convert(shot.At(200, 620)), "and not where the page was scrolled to")

	scrolled, err := page.Evaluate("window.scrollY")
	require.NoError(t, err)
	require.EqualValues(t, 600, scrolled, "the page is scrolled back")
}

// failingScriptEnv has the script TestGotoFailsOnAnAssertsError runs in a process of its own, which it is to fail
const failingScriptEnv = "FLOW_FAILING_SCRIPT"

// The page is random dots, which a PNG cannot make smaller, so its screenshot is over maxScreenshotBytes
const noisePage = `<html><body style="margin:0"><canvas id="noise" width="1280" height="1600"></canvas><script>
const context = document.getElementById("noise").getContext("2d"), image = context.createImageData(1280, 1600)
for (let i = 0; i < image.data.length; i++) image.data[i] = i % 4 === 3 ? 255 : Math.random() * 256
context.putImageData(image, 0, 0)
</script></body></html>`

// An assert after a GOTO that returns an error fails the step, as it does after the other steps, rather than passing
// with nothing checked
func TestGotoFailsOnAnAssertsError(t *testing.T) {
	if script := os.Getenv(failingScriptEnv); script != "" {
		runFailingScript(t, script)
		return
	}
	tests := []struct {
		name, script, want string
	}{
		{"ASSERT_HELD with nothing held", "HOLD /refresh\nGOTO {{ server_url }}/\nASSERT_HELD /refresh\n",
			"site/test.bdd:3: the page sent no request to /refresh to hold"},
		{"SCREENSHOT over its size limit", "GOTO {{ server_url }}/\nSCREENSHOT noise\n", "over the most a screenshot may be"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			// A step fails the test it runs in, so the script is run by this test in a process of its own
			run := exec.Command(os.Args[0], "-test.run=^TestGotoFailsOnAnAssertsError$")
			run.Env = append(os.Environ(), failingScriptEnv+"="+test.script)
			output, err := run.CombinedOutput()
			require.Error(t, err, "the script passed:\n%s", output)
			require.Contains(t, string(output), "Error with ASSERT: GOTO {{ server_url }}/: ")
			require.Contains(t, string(output), test.want)
		})
	}
}

// runFailingScript runs a browser script against a server of the noise page
func runFailingScript(t *testing.T, script string) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(noisePage))
	}))
	t.Cleanup(server.Close)
	pw, err := playwright.Run()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pw.Stop() })
	browser, err := pw.Chromium.Launch()
	require.NoError(t, err)
	t.Cleanup(func() { _ = browser.Close() })
	ScreenshotDir = t.TempDir()

	flow, err := Parse(fstest.MapFS{"site/test.bdd": {Data: []byte(script)}}, "site/test.bdd")
	require.NoError(t, err)
	(&Runner{NewPage: func() (playwright.Page, error) { return browser.NewPage() }}).Run(t, flow, map[string]any{"server_url": server.URL})
}
