# Provider workflows

A configured provider decides where a workspace runs. Registry names such as
`docker` or `kubernetes` can differ from installed configuration names. List
providers and use the exact returned name.

## Select for one workspace

Call `provider_list` when the choice matters. Check `name`, `default`, `status`,
and `version`. Pass the chosen name to `workspace_create.provider`. Omit
`provider` when the default fits. Provider status does not show whether the
workspace container is running.

## Configure

Add a provider only when setup is part of the request. The source can be a
registry name, a GitHub release URL, or a local provider config path. Take
options from provider docs or metadata. Do not guess flag names or repeat
sensitive options in the conversation.

Check the current default before you add. With Devsy 1.38.0 or newer, pass
`use: false` to `provider_add` to install without changing the default. Omitting
`use` has the same effect. Older servers can change the default even with
`use: false`. If the server is old or its version is unknown, use
`devsy provider add <source> --use=false` instead. If the CLI is unavailable,
stop before changing the default. Installation alone does not initialize the
provider. Current versions save the supplied options for initialization.

To use the provider, find the installed name and run
`devsy provider init <configured-name>`. For sensitive options, use the
`DEVSY_PROVIDER_<PROVIDER_NAME>_<OPTION_NAME>` environment variable instead
of passing `--option KEY=VALUE` on the command line. Use an established
credential mechanism to supply the variable without exposing it in shell
history or logs. See [Safety and authority](safety.md). Init does not change
the default. Then check the status and the default with `provider_list` before
you create a workspace. If the user asked only for installation, report that
init is still needed.

After an MCP add, check the default and report any change. Do not turn a request
for one workspace into a default change.

Use `provider_use` only when the user asks to change the default. It affects
later creates that omit a provider and does not move existing workspaces.

## Remove or recover

Deleting a provider changes shared configuration and does not repair a
workspace. It fails if workspaces use the provider. When a provider fails,
diagnose its configuration, connectivity, or runtime. Do not delete or replace
the provider or its dependent workspaces as an automatic repair. Delete or
replace only when the user explicitly authorizes the exact target and action.
