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

- **Contract 1.2.** One capability, `message.send/1`, carries text, notices,
  voice messages, tasks, requests for decisions, answers, progress and
  results between every device and every Inbox; `inbox.query/1` lists the
  agents' sessions and, where the owner allows it, their compact
  transcripts. Devices of contract 1.0 and 1.1 receive exactly what their
  version defines.
- **Routing policy.** The owner decides which device receives what, when
  and how often: switches per device class, device, agent and application,
  quiet hours, a card budget, coalesced progress; secrets are masked before
  they leave the computer.
- **Requests with risk levels.** Approvals, confirmations, plans, questions
  and multi-selects. The first valid answer decides; an expired request is
  denied. A card may approve at most medium risk; grants for a task or a
  time spare repeated approvals.
- **Device group.** Pairing with a one-time code that never travels; each
  device keeps its own identity.
- **Claude Code.** Permission requests, questions and plan approvals are
  answered on a device; long turns appear as tasks with milestones from the
  agent's own plan; the owner's messages reach the running session. Hooks
  and the MCP server are installed only on the owner's command, after a
  printed change and a confirmation.
- **Scheduler.** Starts Claude Code, or another program, for each task that
  a device sends, and reports its progress and result.
- **Several computers.** A desktop can join another Inbox with its pairing
  text: that Inbox's requests appear in the desktop's panel, its tasks are
  mirrored with their conversations, and the owner answers, writes to a
  task or gives it a new one from the desktop. The first answer from any
  device decides.
- **Collaborators.** The owner may let another person's Inbox work with
  named threads: see their tasks, answer requests of low risk, write to
  tasks or submit new ones, for at most 30 days, revocable at any time.
- **Phone wake.** Phones that fetch their messages are woken by a call that
  carries no content when a request waits, at most once per interval.
- **Queries.** `inbox.query/1` lets owner devices read agents, tasks,
  pending requests and messages, declare their version and fetch their
  messages.
- **MCP server.** `notify`, `say`, `ask`, `start_task`, `report_progress`,
  `messages` and more for any MCP client.

## Installation

Each release offers binaries for Linux (amd64, arm64) and macOS (arm64)
with their SHA-256 in `SHA256SUMS`, and `install.sh`, which installs the
binary for the current user without sudo after showing its plan and
verifying the checksum. Download it, check it, read it, then run it:

```sh
curl -fLO https://github.com/ANetResearch/ANet-Inbox/releases/download/v0.3.2/install.sh
curl -fLO https://github.com/ANetResearch/ANet-Inbox/releases/download/v0.3.2/SHA256SUMS
sha256sum --check --ignore-missing SHA256SUMS
sh install.sh
```

See `docs/intro/install.rst` for every file it writes and every request it
makes.

## Quick start

```sh
go build -o anet-inbox ./cmd/anet-inbox
./anet-inbox install --service  # declares the capabilities; starts the server at login
./anet-inbox pair               # pairing text for a device
./anet-inbox notify "The release build finished."
./anet-inbox ask --risk 1 "Write 3 files in ~/project/src"
./anet-inbox hooks install claude   # prints the change and asks first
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
| `contract/` | Contract 1.2: types, validation, shaping and fitting for each receiver, arbitration, pairing; test vectors and JSON Schema |
| `internal/core` | Requests, arbitration, tasks, the delivery queue, queries, upstream Inboxes and the panel |
| `internal/routing` | The owner's routing policy, quiet hours and the card budget |
| `internal/redact` | Masking of secrets |
| `internal/loopback` | A test of two Inboxes, a card and a phone on a fake anet network |
| `internal/scheduler` | Agents started for tasks |
| `internal/store` | The SQLite database |
| `internal/node` | The anet daemon's control and A2A interfaces, configuration changes |
| `internal/service` | The capability endpoints the daemon calls |
| `internal/localapi` | The local HTTP interface for agents |
| `internal/hooks`, `internal/mcp`, `internal/risk` | Claude Code hooks, the MCP server, risk classification |
| `cmd/anet-inbox` | The command line |

## Licence

See [LICENSE](LICENSE).
