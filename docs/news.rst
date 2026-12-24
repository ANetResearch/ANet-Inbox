=============
Release notes
=============

0.4.1 (unreleased)
==================

Ringing phones: the owner hears a finished or failed task, a request and
an agent that needs the owner at the computer on the phone, with the
content sealed end to end, while away from the computer.

* The feature ``ring`` (:ref:`ring`): a phone of 1.1 or later with
  ``pull`` declares it with ``hello`` and the object ``ring`` (the ring
  secret, the relay's URL and a sequence number). ``hello`` and ``sync``
  report its state and a tag of the declaration; the secret appears in no
  record, answer, audit entry or log. The contract version stays 1.3.
* The ringer posts one sealed ring body (AES-256-GCM, padded to 1536
  bytes, keys derived with HKDF-SHA256) per event to the relay over
  HTTPS, with four workers, strict order per phone, retries until a
  deadline and a queue that survives restarts (:ref:`ring-queue`). This
  is the one exchange that does not travel through the anet daemon; the
  relay's host must be the hub's host or one of the policy's
  ``ring_hosts``, and a direct connection to a private or loopback
  address is refused.
* Routing (:ref:`phone-ring`): a result rings when its copy alerts; a
  request rings at once when the owner is away, and later when an owner
  present at creation leaves while it still waits; quiet hours hold it; an
  agent that needs the owner rings at most once per task in ten minutes;
  a request's close rings the other phones it rang. Texts, other notices
  and progress never ring. At most 20 rings per phone in ten minutes. For
  an armed phone a ring replaces the wake of its copy, which is sent after
  all when the ring fails.
* The policy gains ``phone_ring`` (default on) and ``ring_hosts``.
* Presence: a phone that is rung counts as active for 75 seconds after its
  report instead of 180; a report ``visible`` false ends the device's
  waiting reads, and a waiting read that ends afterwards no longer makes
  the device visible again.
* ``StopFailure`` and ``finish_task`` report the terminal's idle time, and
  the finish endpoints of the local interface take ``idle_s``, so that a
  task finished or failed while the owner types alerts no phone. The
  approval of a ``PowerShell`` command carries its command, as ``Bash``
  does.
* ``GET /v1/devices`` lists each phone's ring state; ``GET /v1/status``
  and ``anet-inbox status`` count the ring entries by state.
* Database migration 6 adds the tables ``ring`` and ``ringq``.
* Cards, desktops and phones that do not declare ``ring`` receive exactly
  what ANet Inbox 0.4.0 sent them; a test compares the two versions on a
  fixed script.

0.4.0 (2026-12-24)
==================

Contract 1.3: live sessions, presence, subtasks, starting work in a
project and delegation between the owner's computers.

* Contract 1.3 (:doc:`topics/contract`) extends 1.2 additively; devices of
  1.0 to 1.2 receive what they received before. A device of 1.3 declares
  the features ``live``, ``presence``, ``subtasks`` and ``start`` with
  ``hello``; an Inbox that joins another as a desktop declares
  ``delegate``. ``message.send/1`` and ``inbox.query/1`` are unchanged in
  name and limits.
* Cursors (:doc:`topics/sessions`): ``transcript``, ``session`` and
  ``sessions`` take ``since`` as ``{"epoch", "rev"}`` and answer with the
  changes after it: entries added or changed in place, ordered by
  ``seq``, and the entries removed (reported for seven days). A foreign
  epoch, or a revision outside the session's range, is answered with
  ``reset`` and the newest page.
* Waiting reads: ``wait_s`` (at most 15 seconds) holds the query until
  something changes; one per device, query and session, four per device
  (``wait_limit``). A waiting read of the list answers two seconds after a
  change and at most once every five seconds per device. The Inbox indexes
  a transcript as soon as the agent's hooks report activity. Switching
  masking on or off resets every session's cursor.
* Presence: the query ``presence`` and waiting reads tell the Inbox what
  the owner sees. A notice, text or result about a task the owner is
  looking at alerts no device; otherwise only the most recently active
  device alerts (:ref:`presence-routing`). Requests keep their rules: a
  window of ANet One on screen is not the owner's presence.
* Subtasks: the task object carries ``parent``, ``ref`` (the global
  session reference) and ``parent_title``; sessions carry ``parent``,
  ``ref`` and ``children``; ``sessions`` takes ``roots``.
* Starting work from a device (:ref:`start-task`): ``task.op`` ``new``
  with ``project``, ``role`` and ``title``, and the query ``projects`` (the
  projects opened in ANet One within 30 days and the folder *ANet Tasks*).
  Unknown projects and roles are refused.
* Run on (:ref:`run-on`): the owner's application reads the projects of a
  computer whose Inbox this one joined and starts a task there (``POST
  /v1/computers/projects``, ``POST /v1/computers/tasks``), with the same
  query and message a device uses; computers of 1.2 or older are refused
  with ``not_supported`` before anything is sent. A start takes the
  caller's ``id``, so a repeated request sends nothing twice; a refused
  task's result is a sentence, not a code. Two computers that each joined
  the other's Inbox reach each other: a task started there, its
  cancellation and an answer to a request are taken from the desktop.
* Delegation (:ref:`delegation`): ``task.op`` ``delegate`` between the
  owner's computers, accepted only where the owner turned on *accept work
  from agents on* the sending computer (``anet-inbox computers``; turned
  off when the computer is removed); one hop, checked on the delegating
  task or session, which a delegation must name; the result returns with
  ``reply_to``; a delegation not accepted within 24 hours ends as
  ``unstarted``; the brief is deleted once the delegation is accepted or
  ends. An Inbox declares itself again to its upstreams after an upgrade.
* The local interface for ANet One (:ref:`local-one`, :ref:`local-computers`):
  registration, projects, work, compact copies of sessions kept only while
  a device may read transcripts and masked as Claude Code transcripts are
  (credential files included), desktop presence, computers and
  delegations. Request bodies are limited to 1 MiB (16 MiB for entries);
  larger ones are refused with status 413. ``POST /v1/query`` passes the request's context, so a
  waiting read ends with its caller.
* The store gains migration 5 (session cursors, tombstones, task parents
  and routes, delegations).

0.3.2 (2026-12-12)
==================

Contract 1.2: sessions, prompts, compact transcripts and resumption.

* Contract 1.2 (:doc:`topics/contract`) extends 1.1 additively; devices
  of 1.0 and 1.1 receive what they received before. A device of 1.2
  declares the features ``session``, ``transcript`` and ``resume`` with
  ``hello``; the version in effect is the lower of the device's and the
  Inbox's (vectors in ``contract/vectors/hello.json``).
* The task object of a turn carries ``session`` (an opaque key), ``turn``,
  ``origin`` (``owner`` or ``system``) and ``prompt``, the owner's masked
  prompt of at most 1000 bytes. A background task's notification that
  Claude Code injects as a prompt is a turn of origin ``system`` titled
  with its summary, no longer a turn titled with the notification's text.
* Queries ``sessions``, ``session``, ``transcript`` and ``entry``
  (:ref:`sessions`): every session with its turns, including those too
  short to be shown; compact transcripts read from Claude Code's own file
  at request time and masked, the Inbox keeping only an index; one entry
  in full, with a diff for file edits.
* Resumption (:ref:`resume`): a text with ``resume`` to a turn of an ended
  session runs ``claude -p --resume`` in the session's directory; the
  acknowledgement carries ``resumed`` and ``task_id``.
* The answer scope ``session`` allows the same tool (for Bash, the same
  command) for the rest of a session, at most at medium risk. The owner's
  note on a denial reaches Claude.
* The result of a turn alerts phones only while the owner is away from the
  terminal.
* Routing switches ``sessions``, ``prompts`` (on), ``transcripts``,
  ``transcripts_tool_output`` and ``resume`` (off), per Inbox, class and
  device (:ref:`session-switches`), and ``anet-inbox policy``.
* The local interface: ``POST /v1/query`` answers the owner's application
  on this computer as the node answers a device; the query proxy passes
  the session queries; ``hello`` to an upstream declares the features of
  1.2 the application asks for; a text with ``resume`` is answered with
  ``resumed`` and ``turn`` (:doc:`reference/local-api`).
* The hooks read ``transcript_path`` and ``prompt_id``; ``PostToolUse``
  records the session's latest activity.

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
