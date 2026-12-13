# Changelog

## Unreleased

- Sign-in: the plugin now signs in at `https://api.phron.net/oauth/token` with only the client ID and secret. `project_id`, `scope`, `PHRON_PROJECT_ID` and `PHRON_SCOPE` are removed; a configuration that sets them must drop them. `token_url` and `PHRON_TOKEN_URL` still override the endpoint.
