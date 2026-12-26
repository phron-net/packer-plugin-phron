# Changelog

## 0.4.3

- With `workspace_id` set, the temporary SSH key is now saved in that Workspace too. It was saved in the Organization's default Workspace, whose keys a Server of another Workspace cannot use.
- The documentation says that an individual account has API clients too.

## 0.4.2

- The disk backup is asked for with a `request_id`, so a call sent twice takes one disk backup, not two billed ones.
- Requires `github.com/phron-net/api` v0.143.0.

## 0.4.1

- The sign-in and SSH tunnel code is part of the plugin, which no longer requires `github.com/phron-net/phron-cli`. No change in behaviour.
- A build whose disk backup fails says why.
- Requires `github.com/phron-net/api` v0.135.0.

## 0.4.0

- Sign-in: the plugin now signs in at `https://api.phron.net/oauth/token` with only the client ID and secret. `project_id`, `scope`, `PHRON_PROJECT_ID` and `PHRON_SCOPE` are removed; a configuration that sets them must drop them. `token_url` and `PHRON_TOKEN_URL` still override the endpoint.
- Requires `github.com/phron-net/phron-cli` v0.3.0 and `github.com/phron-net/api` v0.54.0.
