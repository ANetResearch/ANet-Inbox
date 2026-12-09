# ANet Inbox

ANet Inbox connects the agents that run on a computer (Claude Code, MCP
clients, scripts) with the owner's devices: ANet Card, the ANetHi phone
application and the desktop applications. Agents send notices, ask for
decisions and receive tasks; devices show them, answer them and send new
instructions.

The Inbox runs beside the [anet](https://github.com/ANetResearch) daemon.
Every exchange is a signed capability call between ANet nodes, so devices and
agents need no shared network and no open ports.

## Features

- **Contract 1.0.** One capability, `message.send/1`, carries text, notices,
  voice messages, tasks, requests for decisions, answers, progress and
  results between every device and every Inbox.
- **Requests with risk levels.** The first valid answer decides; an expired
  request is denied. A card may approve at most medium risk.
- **Device group.** Pairing with a one-time code that never travels; each
  device keeps its own identity.
- **Claude Code.** Permission requests are approved or denied on a device.
- **Scheduler.** Starts Claude Code, or another program, for each task that
  a device sends, and reports its progress and result.
- **Several computers.** A desktop can belong to another Inbox: its requests
  appear in the desktop's panel, and the first answer from any device decides.
- **Queries.** `inbox.query/1` lets owner devices read agents, pending
  requests and messages.
- **MCP server.** `notify`, `ask`, `next_task`, `finish_task` and more for any
  MCP client.

## Quick start

```sh
go build -o anet-inbox ./cmd/anet-inbox
./anet-inbox install --service  # declares the capabilities; starts the server at login
./anet-inbox pair               # pairing text for a device
./anet-inbox notify "The release build finished."
./anet-inbox ask --risk 1 "Write 3 files in ~/project/src"
./anet-inbox hooks install claude
```

## Documentation

The documentation is in `docs/` (Sphinx). To build it:

```sh
pip install -r docs/requirements.txt
sphinx-build -b html docs docs/_build/html
```

## Layout

| Path | Contents |
| --- | --- |
| `contract/` | Contract 1.0: types, validation, fitting to device limits, pairing; test vectors and JSON Schema |
| `internal/core` | Requests, arbitration, tasks, the delivery queue, queries, upstream Inboxes and the panel |
| `internal/scheduler` | Agents started for tasks |
| `internal/store` | The SQLite database |
| `internal/node` | The anet daemon's control and A2A interfaces, configuration changes |
| `internal/service` | The capability endpoints the daemon calls |
| `internal/localapi` | The local HTTP interface for agents |
| `internal/hooks`, `internal/mcp`, `internal/risk` | Claude Code hooks, the MCP server, risk classification |
| `cmd/anet-inbox` | The command line |

## Licence

See [LICENSE](LICENSE).
