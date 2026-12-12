=============
Release notes
=============

0.3.1 (2026-12-12)
==================

Quiet requests and spoken answers on cards.

* Two card features (:doc:`topics/contract`, section *Features*), declared
  by the program that registers a card for firmware 0.6.0 and later:
  ``quiet`` (a request marked ``quiet`` is shown without an alert) and
  ``question.voice`` (a question with free text is answered by speaking on
  the card; the card sends the transcript as ``answer.text``).
* During quiet hours with ``asks`` ``quiet``, a card without the feature
  ``quiet`` receives the request when the quiet hours end, as with
  ``hold``, instead of alerting at night.
* A card with ``question.voice`` receives the form ``question`` with
  ``form`` and ``free``, the free text bounded by the card's text limit;
  a question with free text and fewer than two options now reaches such a
  card as a request instead of a notice.
* ``install`` for an Inbox outside ``~/.anet-inbox`` (``ANET_INBOX_DIR``)
  writes a login service of its own (``org.agentnetwork.anet-inbox.<hash>``;
  on Linux ``anet-inbox-<hash>.service``), and an Inbox on a node outside
  ``~/.anet`` declares its capabilities on that node itself. Before, such
  an install replaced the default Inbox's login service, and on a Mac with
  ANet Local it left its declarations to ANet Local, which writes only the
  node in ``~/.anet``.

0.3.0 (2026-12-12)
==================

Waking phones, other computers' tasks, collaborators and installation.

* Phones of contract 1.1 that fetch their messages (``pull``) are woken
  with a ``message.send/1`` call that carries no content, exactly
  ``{"kind":"wake","n":<n>}`` (:ref:`wake`), when a request or an alerting
  message waits for them: at most one wake per ``phone_wake_every_s``
  (new, default 120 seconds), bursts coalesced, none for what is delivered
  without an alert during quiet hours, a held request waking the phone
  when its hold ends (:ref:`phone-wake`). ``phone_wake``, recorded since
  0.2, now takes effect and stays on by default. Cards, desktops and
  devices of contract 1.0 are never woken.
* Another computer's tasks (:doc:`topics/members`): ``anet-inbox upstreams
  join`` joins another Inbox of the owner's with its pairing text as a
  desktop of contract 1.1; ``upstreams hello`` upgrades a membership made
  as 1.0. The upstream's tasks are mirrored with their conversations, and
  the owner answers every form of 1.1, writes to a task, cancels it or
  gives the upstream a new task from this computer, with each outcome
  recorded. The query proxy passes only the operations that read. New
  local routes under ``/v1/upstreams``.
* Collaborator grants (:doc:`topics/collaborators`): the owner lets another
  person's Inbox see the tasks of named threads, answer their requests of
  low risk (once), write to their tasks or give them new tasks, for at most
  30 days, revocable at any time; made only on this computer
  (``anet-inbox grants add``, ``POST /v1/grants``). Agents receive a
  collaborator's words marked as untrusted input. Refusals use the
  existing reasons; a malformed grant is ``bad_grant``.
* Installation (:doc:`intro/install`): ``install.sh`` installs a release
  for the current user without ``sudo``, after printing its plan and
  asking (``--yes`` for unattended use), verifying the binary's SHA-256
  against the release's ``SHA256SUMS``; on Linux it writes the systemd
  user unit without enabling it. The npm package ``anet-inbox-install``
  runs the same script on command and runs nothing when installed.
  ``make dist`` builds the release binaries for linux/amd64, linux/arm64
  and darwin/arm64 with their checksums; the release workflow runs it for
  a version tag and attaches the files to a draft release.
* Fixed: a coalesced entry (such as progress) rewritten while its earlier
  message was being sent was marked as sent, and the newer message was
  lost; it now stays queued and the newer message follows. The query
  ``sync`` reads and marks entries in one transaction for the same reason.
* The database schema moves to version 3; version 0.2 still opens it.

0.2.0 (2026-12-12)
==================

Contract 1.1 and the owner's routing policy.

* Contract 1.1, compatible with 1.0: the task object (title, application,
  originating device, host, start, follow-up), lifecycle events and
  percentage in ``status``, the request forms ``confirm``, ``plan``,
  ``question``, ``multi``, ``questions`` and ``elicitation``, answers with
  free text, several options or per-question values, and the surface that
  answered (``via``). Every message is shaped for its receiver: devices of
  contract 1.0, including today's card firmware, ANet Local and ANet One,
  receive exactly what contract 1.0 defines. New JSON Schema for queries and
  new test vectors for shaping and arbitration.
* ``inbox.query/1`` gains ``hello`` (a device declares its version,
  features, limits and name), ``tasks``, ``task`` and ``sync`` (devices
  that fetch their messages instead of being called). The pairing entry
  may name the device's version.
* The routing policy: switches per device class and per device, rules per
  agent thread and application, quiet hours (cards, 22:00 to 07:30, with
  requests held until they end), a card budget with an hourly digest,
  coalesced progress, provisional turns, follow-up tasks and a switch for
  a content-free phone wake (delivered by a later version). Every
  behaviour is a switch with a default; ``anet-inbox routing`` and
  ``/v1/routing`` change them.
* Arbitration of the new forms; answers from surfaces away from the
  application allow at most medium risk; scope grants for a task or a time
  allow later approvals of the same kind without asking, and can be listed
  and revoked (``anet-inbox grants``).
* Agent tasks declared by agents, with status, texts, results, the owner's
  inbound texts and cancellation; turns of interactive sessions; owner
  presence.
* Claude Code as a routed agent (:doc:`topics/claude-code`): hooks in
  three profiles, ``decisions`` (permission requests, ``AskUserQuestion``
  questions, plan approvals and one-field MCP elicitations, answered on the
  devices), ``progress`` (turns as provisional tasks, milestones from the
  agent's own plan, results and failures) and ``messages`` (the owner's
  messages reach Claude at the next tool call or at the end of the turn,
  and wait for the next turn after it). Questions and plan approvals reach
  the devices only while the owner is away, decided from presence reports
  and the idle time of the session's terminal (switch ``away_after_s``).
  Verified with Claude Code 2.1.339.
* ``anet-inbox hooks install|uninstall|status claude`` and ``anet-inbox mcp
  install|uninstall claude``: nothing is installed without the owner's
  command; each change is printed and confirmed, keeps a backup, and leaves
  every other setting as it was. ``--dry-run`` and ``--json`` serve
  applications that show their own confirmation.
* MCP tools of contract 1.1 (:doc:`topics/mcp`): ``say``, ``ask`` with the
  forms of 1.1, ``start_task``, ``report_progress`` with ``n``/``of``,
  ``messages``; tools attach to the turn the hooks opened. ``send`` and
  ``task_input`` remain accepted.
* The command line gains ``task`` and ``messages`` for scripts, and
  ``ask --choice|--question|--multi``.
* Scheduled Claude Code runs report the agent's plan as milestones.
* ``ANET_INBOX_LONG_TURN_S`` is no longer read; the policy's
  ``visible_after_s`` replaces it.
* Secrets are masked in what agents send to devices (switch ``redact``).
* Retention: content 30 days and the audit trail 90 days by default, both
  switchable.
* The database migrates in place; the previous version still opens a
  migrated database.
* The local interface and the command line gain the task list, the
  routing policy, grants and queries of an upstream Inbox.

0.1.0 (unreleased)
==================

First version.

* Contract 1.0: ``message.send/1`` with the kinds text, notice, voice,
  quick, task, answer, ask, status, result, close and read; ``inbox.pair/1``.
* The device group, pairing with a one-time code, per-device limits and
  features.
* Requests with risk levels, scopes, first-answer arbitration and expiry as
  denial.
* Tasks from devices to agents, with progress and results.
* A persistent delivery queue with retries; devices are served at the same
  time, cards and phones before computers.
* Claude Code hooks, an MCP server, a command line and a local HTTP API.
* The scheduler: Claude Code, or another program, started for each task.
* ``inbox.query/1`` for owner devices.
* Several computers: a desktop that belongs to another Inbox, the panel and
  its local API.
* Read marks passed on to the owner's other devices; voice messages without a
  transcript are refused with ``no_transcript``.
* Plain-text results and notices for cards.
* ``install --service`` (LaunchAgent, systemd user unit) and declarations
  through ``service.d`` on a Mac with ANet Local.
