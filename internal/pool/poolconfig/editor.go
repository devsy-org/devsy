package poolconfig

import (
	"reflect"

	"github.com/devsy-org/devsy/internal/pool/spawnpolicy"
	"github.com/google/jsonschema-go/jsonschema"
)

const schemaString = "string"

func EditorSchema() (*jsonschema.Schema, error) {
	root, err := jsonschema.For[Pool](&jsonschema.ForOptions{
		TypeSchemas: map[reflect.Type]*jsonschema.Schema{
			durationType: {
				Type:        schemaString,
				Description: "Go duration, for example 15m or 1h30m. Zero uses the default.",
			},
		},
	})
	if err != nil {
		return nil, err
	}
	root.Schema = "http://json-schema.org/draft-07/schema#"
	root.Title = "Devsy agent pool"
	root.Description = "Run devsy pool validate for the full checks."
	root.Properties["apiVersion"].Enum = []any{APIVersion}
	root.Properties["kind"].Enum = []any{Kind}
	root.Properties["metadata"].Properties["name"] = nameSchema(maxPoolNameLength)
	configureSpecSchema(root.Properties["spec"])
	return root, nil
}

func nameSchema(limit int) *jsonschema.Schema {
	return &jsonschema.Schema{
		Type:      schemaString,
		Pattern:   namePattern.String(),
		MaxLength: new(limit),
	}
}

func configureSpecSchema(spec *jsonschema.Schema) {
	spec.Required = []string{"source", "provider", "agents"}
	fields := spec.Properties
	fields["source"].Properties["repo"].MinLength = new(1)
	provider := fields["provider"].Properties["name"]
	provider.MinLength = new(1)
	provider.Description = "Use docker to run a pool on this Linux host."
	for _, section := range []string{"capacity", "lifecycle", "egress", "audit"} {
		fields[section].Required = nil
	}
	for _, limit := range fields["capacity"].Properties {
		limit.Minimum = new(0.0)
	}
	fields["capacity"].Properties["maxConcurrent"].Description = "Concurrent jobs. Defaults to one."
	fields["capacity"].Properties["maxQueued"].Description = "Additional jobs allowed to wait for a slot."
	fields["audit"].Properties["retainDays"].Minimum = new(0.0)
	agents := fields["agents"]
	agents.MinProperties = new(1)
	agents.PropertyNames = nameSchema(maxNameLength)
	command := agents.AdditionalProperties.Properties["command"]
	command.Types = nil
	command.Type = "array"
	command.MinItems = new(1)
	command.Description = "Program and arguments to run in a fresh workspace."
	configureLimitSchema(fields["workspace"].Properties["limits"])
	configureEgressSchema(fields["egress"])
	configureCredentialSchema(fields["credentials"].Items)
}

func configureLimitSchema(limits *jsonschema.Schema) {
	fields := limits.Properties
	fields["cpus"] = &jsonschema.Schema{
		Type:        "number",
		Minimum:     new(float64(minNanoCPUs) / spawnpolicy.NanoPerCPU),
		Maximum:     new(float64(spawnpolicy.MaxNanoCPUs) / spawnpolicy.NanoPerCPU),
		Description: "CPU limit per workspace, including fractional CPUs.",
	}
	fields["pids"] = &jsonschema.Schema{
		Type: "integer", Minimum: new(1.0), Maximum: new(float64(spawnpolicy.MaxPids)),
		Description: "Maximum processes and threads per workspace.",
	}
	fields["memory"] = &jsonschema.Schema{
		Type: schemaString, Description: "Docker memory limit per workspace, for example 4g.",
	}
}

func configureEgressSchema(egress *jsonschema.Schema) {
	egress.Properties["default"].Enum = []any{EgressDeny}
	rule := egress.Properties["allow"].Items
	rule.OneOf = []*jsonschema.Schema{{Required: []string{"host"}}, {Required: []string{"cidr"}}}
	rule.Properties["host"].Description = "DNS name or wildcard such as *.example.com."
	ports := rule.Properties["ports"]
	ports.Description = "Allowed ports. Defaults to HTTPS (443)."
	ports.UniqueItems = true
	ports.Items.Minimum = new(1.0)
	ports.Items.Maximum = new(float64(maxPort))
}

func configureCredentialSchema(grant *jsonschema.Schema) {
	fields := grant.Properties
	fields["name"] = nameSchema(maxNameLength)
	for _, key := range []string{"githubApp", "route"} {
		fields[key].Types = nil
		fields[key].Type = "object"
	}
	fields["mode"].Enum = []any{ModeInject, ModeMint}
	fields["mode"].Description = "pool up supports inject only. Mint is accepted by pool validate for planning."
	fields["secret"].Description = "Secret reference such as local:local/API_KEY. Never put the key itself here."
	grant.If = &jsonschema.Schema{
		Properties: map[string]*jsonschema.Schema{"mode": {Enum: []any{ModeInject}}},
	}
	grant.Then = &jsonschema.Schema{Required: []string{"secret", "route"}}
	grant.Else = &jsonschema.Schema{Required: []string{"githubApp"}}
	fields["deliver"].Items.Enum = []any{DeliverGitHelper, DeliverGHEnv}
	fields["deliver"].UniqueItems = true
	route := fields["route"].Properties
	route["name"] = nameSchema(maxNameLength)
	route["upstream"].Description = "HTTPS origin for requests using the credential."
	allow := route["allow"]
	allow.MaxItems = new(maxRouteRules)
	allow.Items.Properties["paths"].MinItems = new(1)
	methods := allow.Items.Properties["methods"].Items
	for _, method := range routeRuleMethods {
		methods.Enum = append(methods.Enum, method)
	}
}
