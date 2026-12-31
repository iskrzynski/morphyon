# Morphyon

![Morphyon logo](docs/logo.webp)

**Version 0.0.1-alpha.** This is an early version. The proxy, the recording and the panel work. Decision paths and the local model are planned.

Morphyon sits between you and a model server that you choose: a provider's API, a gateway or a server on your own computer. It passes requests and responses through unchanged and, in the background, records what the model did step by step and how each step went. Later stages will turn these recordings into decision paths that a local model can follow.

The database receives the model's name, the time, and actions described only with words from fixed lists, such as `RUN go test, error`. Morphyon does not write conversations, code, file names or access keys to disk.

The project page in `docs/index.html` explains the idea in more detail, in English and Polish.

## Getting started

You only need Go 1.27.

```powershell
go run .
```

1. Open the panel at http://127.0.0.1:4101 and sign in as `admin` with the password `admin`. You can change the password and the panel language (English or Polish) in the Settings tab.
2. In "Target server", enter the address your tool uses today, for example `https://api.anthropic.com`. Click "Check", then "Save settings".
3. Start Claude Code through Morphyon. This command affects one session only and does not change your settings:

```powershell
claude --settings '{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:4100"}}'
```

Your access key stays the same. A request appears in the Requests tab once its response has finished, and the model's actions appear in the Sessions tab. For now, only Claude Code sessions are recorded. Traffic from other tools passes through without being recorded.

**If the panel stays empty,** run `/status` in Claude Code. The `Anthropic base URL` line shows the address in use. If your company sets it through managed settings, only an administrator can change it. Setting `ANTHROPIC_BASE_URL` in the console is not enough when the address is also in `settings.json`, because the file takes precedence.

## Addresses and settings

| What | Default | Where to change it |
|---|---|---|
| Address for tools | `127.0.0.1:4100` | in the panel, takes effect after a restart |
| Panel | `127.0.0.1:4101` | `go run . -panel 127.0.0.1:5000` |
| Settings file | `morpheon.json` in the current folder | `go run . -settings D:\morpheon.json` |
| SQLite database | `morpheon.db` in the current folder | `go run . -database D:\morpheon.db` |

Other settings take effect as soon as you save them. The panel has no HTTPS, so it opens only on the computer that runs Morphyon.

**Forgotten password:** the account is stored in `morpheon.db`. Deleting that file brings back `admin` / `admin`, but also removes the recorded sessions.

## Tests

```powershell
go test ./...
go test -run '^$' -bench . ./internal/proxy   # delay added by Morphyon
```
