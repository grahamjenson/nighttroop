module workflow.t1d.nz

go 1.27.0

require (
	github.com/robfig/cron/v3 v3.0.1
	github.com/stretchr/testify v1.12.1
	gopkg.in/yaml.v3 v3.0.1
	statemachine.t1d.nz v0.0.0
)

require go.yaml.in/yaml/v3 v3.0.5 // indirect

replace statemachine.t1d.nz => ../statemachine
