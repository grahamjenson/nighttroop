module github.com/grahamjenson/nighttroop/modules/workflow

go 1.27.0

require (
	github.com/grahamjenson/nighttroop/modules/statemachine v0.0.0-20261226191307-67a54813a2fc
	github.com/robfig/cron/v3 v3.0.1
	github.com/stretchr/testify v1.12.1
	gopkg.in/yaml.v3 v3.0.1
)

require go.yaml.in/yaml/v3 v3.0.5 // indirect

replace github.com/grahamjenson/nighttroop/modules/statemachine => ../statemachine
