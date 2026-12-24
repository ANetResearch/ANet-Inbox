=========
Local API
=========

The Inbox serves HTTP with JSON bodies on the Unix socket
``~/.anet-inbox/run/inbox.sock``. The socket is readable and writable by its
owner only; there is no other authentication. Errors are answered with
status 422 and ``{"error": "<code>", "message": "<text>"}``.

Parameters named ``wait`` are seconds to wait for a change before the
answer.

A request body is at most 1 MiB; ``POST /v1/one/sessions/{key}/entries``
takes at most 16 MiB. A larger body is refused with status 413 and
``{"error": "too_large"}``.

.. list-table::
   :header-rows: 1
   :widths: 36 64

   * - Endpoint
     - Purpose
   * - ``GET /v1/status``
     - Node, devices, pending requests, delivery queue, and ``rings``: the
       ring entries of the last two days by state (``due``, ``check``,
       ``sent``, ``dropped``, ``skipped``; :ref:`ring-queue`).
   * - ``POST /v1/notify``
     - Sends a notice: ``text``, ``title``, ``thread``, ``agent``, ``pri``,
       ``kind`` (``notice`` or ``text``).
   * - ``POST /v1/ask?wait=S``
     - Creates a request (fields as in :doc:`../topics/requests`: ``text``,
       ``risk``, ``category``, ``options``, ``deny``, ``scopes``, ``ttl_s``,
       ``reason``, ``detail``, ``preview``, ``thread``, ``agent``,
       ``task_id``, ``source``, ``headless``; in 1.1 ``form``, ``free``,
       ``multi``, ``questions``, ``default``, ``app``, ``present``,
       ``source_ref`` (the session: the request joins its open turn) and
       ``idle_s`` (seconds since the last input at the session's terminal,
       for the decision whether the owner is away); in 1.2 ``tool`` and
       ``command`` (the tool and, for Bash, the exact command, so that an
       answer may allow them for the rest of the session)) and waits up to
       ``wait`` seconds for the outcome. A request routed only while the
       owner is away is refused with ``owner_present``.
   * - ``GET /v1/ask?id=ID&wait=S``
     - Reads a request and its outcome.
   * - ``POST /v1/ask/cancel``
     - Withdraws a request: ``{"id": ...}``.
   * - ``GET /v1/tasks/next?wait=S&thread=T``
     - Takes the next task.
   * - ``GET /v1/tasks/input?id=ID``
     - Follow-up messages of a task.
   * - ``POST /v1/tasks/progress``
     - Progress of a task.
   * - ``POST /v1/tasks/finish``
     - Finishes a task: ``id``, ``state``, ``text``, and ``idle_s`` (0.4.1;
       seconds since the last input at the session's terminal, for the
       decision whether the owner is away: a result while the owner types
       reaches the devices without an alert and rings no phone).
   * - ``GET /v1/messages?thread=T&after=SEQ&limit=N&wait=S``
     - Messages, oldest first.
   * - ``GET /v1/devices``, ``POST /v1/devices``,
       ``POST /v1/devices/remove``
     - The device group. From 0.4.1 each phone that declared the feature
       ``ring`` lists ``ring``, its state as in the phone's report
       (:ref:`ring`), and ``ring_at``, the time of that state; the ring
       secret is never listed.
   * - ``POST /v1/pair``
     - Opens a pairing window: ``{"minutes": N}``.
   * - ``GET /v1/panel?since=SEQ&wait=S``
     - The panel (:doc:`../topics/members`): ``seq``, ``name``, ``asks``,
       ``recent``, ``inboxes``. Returns when ``seq`` passes ``since``, or
       after ``wait`` seconds (at most 60).
   * - ``POST /v1/panel/answer``
     - Answers a request of this Inbox (``inbox`` empty) or of an upstream:
       ``{"id", "inbox", "choice", "hold"}``, and in 1.1 ``choices``,
       ``values``, ``text``, ``scope``, ``until``, ``auth``, ``via``.
       Returns the acknowledgement.
   * - ``POST /v1/panel/send``
     - Sends an instruction: ``{"inbox", "text"}``.
   * - ``GET /v1/upstreams``, ``POST /v1/upstreams``,
       ``POST /v1/upstreams/remove``
     - The Inboxes this Inbox belongs to as a desktop device
       (:doc:`../topics/members`): ``inboxes``, each with ``aid``,
       ``name``, ``added`` and ``peer``; adding one takes ``{"aid", "name",
       "peer"}`` (``peer``: another person's Inbox); removing one ``{"aid"}``.
   * - ``POST /v1/upstreams/join``
     - Joins another Inbox of the owner's with its pairing text:
       ``{"text"}``. Returns the upstream.
   * - ``POST /v1/upstreams/{aid}/hello``
     - Declares this Inbox to an upstream as a desktop of this Inbox's
       contract; returns the upstream's answer. An optional body
       ``{"contract": "1.2", "features": [...]}`` adds the features of 1.2
       that the owner's application reads through the query proxy
       (``session``, ``transcript``, ``resume``; others are ignored) to the
       features the Inbox declares as a member. They are kept: a later
       call without a body declares them again. They are never declared to
       another person's Inbox.
   * - ``POST /v1/upstreams/{aid}/query``
     - Passes an ``inbox.query/1`` call (``tasks``, ``task``, ``pending``,
       ``agents``, ``messages``, ``get``, ``devices``, and in 1.2
       ``sessions``, ``session``, ``transcript``, ``entry``) to an upstream
       and returns its answer (at most 20 seconds); other operations are
       refused with ``bad_op``. A refusal of a query of 1.2 by the upstream
       carries the upstream's code (``transcript_off``,
       ``unknown_session``, ``bad_op`` while this Inbox has not declared the
       feature, and so on).
   * - ``GET /v1/upstreams/tasks?state=S&since=T&limit=N``,
       ``GET /v1/upstreams/{aid}/tasks?...``
     - Mirrored tasks of every upstream, or of one: ``tasks``, newest
       first, each with ``inbox``, ``inbox_name``, ``peer``, ``id``,
       ``thread``, ``title``, ``app``, ``agent``, ``state``, ``progress``,
       ``result``, ``created``, ``updated`` and ``waiting`` (the ids of its
       open requests). ``state`` ``open`` (default), ``ended`` or ``all``;
       ``limit`` 50 by default, at most 200.
   * - ``POST /v1/upstreams/{aid}/tasks/refresh``
     - Reads the upstream's task list through the query proxy into the
       mirror; returns ``tasks``, the number read.
   * - ``GET /v1/upstreams/{aid}/tasks/{id}?refresh=1``
     - One mirrored task with its conversation: ``task`` and ``messages``
       (each with ``id``, ``kind``, ``message``, ``state``, ``verdict``,
       ``received``, ``updated``), oldest first. With ``refresh=1`` the
       task is read from the upstream first.
   * - ``POST /v1/upstreams/{aid}/tasks/{id}/message``
     - The owner's text to an upstream's task: ``{"text"}``. With
       ``"resume": true`` (1.2) the text resumes the upstream's session
       (:ref:`resume`): it is sent at once and the answer waits for the
       upstream's decision (at most 20 seconds): ``id``, ``state``
       ``sent``, ``task`` (``accepted``, or ``input`` when a turn of the
       session was still open), ``resumed`` and ``turn``, the new turn's id.
       Refusals carry the upstream's code: ``resume_off``,
       ``session_busy``, ``unknown_session``, ``no_agent``.
   * - ``POST /v1/upstreams/{aid}/tasks/{id}/cancel``
     - Asks an upstream to cancel a task.
   * - ``POST /v1/upstreams/{aid}/tasks``
     - Gives an upstream a new task: ``{"thread", "text"}`` (``thread``
       empty: the upstream's default). The three calls above (the text
       without ``resume``) return ``id`` and ``state`` ``sent``; the
       outcome appears in the mirror.

The outcome of a request has ``state`` (``waiting``, ``allowed``,
``denied``, ``chosen``, ``expired``, ``cancelled``), ``expires``, and for a
decided request ``choice``, ``option``, ``scope``, ``until`` and ``by``;
in 1.1 also ``choices``, ``values`` (for question-like forms, per question
the labels chosen or the free text), ``via`` and ``grant`` (the grant that
allowed it without asking).

Agent tasks
===========

See :doc:`../topics/tasks`.

.. list-table::
   :header-rows: 1
   :widths: 36 64

   * - Endpoint
     - Purpose
   * - ``POST /v1/agent/tasks``
     - Declares a task: ``thread``, ``agent``, ``app``, ``source``,
       ``title``, ``source_ref``, ``headless``, ``provisional``,
       ``visible_after_s``, ``attach`` (return the open task of the
       thread's agent, shown, instead of a new one). Returns ``id``,
       ``fresh`` (false when the source reference already had an open
       task), ``state`` and ``provisional``.
   * - ``GET /v1/agent/tasks/open?thread=T``
     - The task the agent of a thread works on: ``task`` (``id``,
       ``thread``, ``title``, ``provisional``) or null.
   * - ``POST /v1/agent/tasks/{id}/status``
     - ``ev``, ``state``, ``step``, ``n``, ``of``, ``pct``.
   * - ``POST /v1/agent/tasks/{id}/say``
     - ``text``, ``pri``.
   * - ``POST /v1/agent/tasks/{id}/finish``
     - ``state``, ``text``, ``agent``, and ``idle_s`` (0.4.1) as for
       ``POST /v1/tasks/finish``.
   * - ``GET /v1/agent/tasks/{id}/inbound?wait=S``
     - ``inputs`` (the owner's texts not yet taken), ``state``, ``ended``.
       Waits up to ``wait`` seconds (at most 600).
   * - ``POST /v1/turns``
     - An event of an interactive session (:doc:`../topics/tasks`):
       ``event`` (``start``, ``stop``, ``fail``, ``interrupt``, ``end``,
       ``idle``, ``deliver``, ``plan``, ``attention``), ``source``,
       ``source_ref``, ``task_id`` (a run bound to a task), ``thread``,
       ``agent``, ``app``, ``title``, ``text``, ``headless``, ``deliver``
       (with ``start`` and ``stop``: take the owner's messages), ``plan``
       (``replace``, ``items`` of ``id``, ``subject``, ``active``,
       ``status``) and ``idle_s``; in 1.2 ``transcript``, ``cwd``,
       ``prompt_id`` (with ``start``) and ``activity`` (with
       ``deliver``). Returns ``task``, ``state``,
       ``provisional`` and ``inbound``, the owner's messages taken.
   * - ``POST /v1/presence``
     - The owner is, or is no longer, at this computer: ``present``,
       ``ttl_s`` (default 60, at most 600).

The owner's tasks, policy and grants
====================================

.. list-table::
   :header-rows: 1
   :widths: 36 64

   * - Endpoint
     - Purpose
   * - ``GET /v1/tasks?state=S&since=T&limit=N``
     - Tasks: ``state`` ``open`` (default), ``ended`` or ``all``. An
       ended turn reports ``held``, the number of the owner's messages
       waiting for the session's next turn.
   * - ``GET /v1/tasks/{id}``
     - One task with its messages, requests and the owner's texts.
   * - ``POST /v1/tasks/{id}/message``
     - The owner's text to a task: ``{"text"}``. Returns ``id`` and
       ``task`` (``input``, or ``accepted`` for a follow-up task). With
       ``"resume": true`` (1.2), a text to a turn of an ended session
       resumes the session (:ref:`resume`) and the answer adds ``resumed``
       and ``turn``, the new turn's id (absent when the turn did not start
       within ten seconds); a turn of the session still open takes the
       text as any text. Refusals: ``resume_off``, ``session_busy``,
       ``unknown_session``, ``no_agent``.
   * - ``POST /v1/query``
     - This Inbox's ``inbox.query/1`` for the owner's application on this
       computer: the body is the query (:ref:`query`), the answer is the
       one a device receives through the node, and refusals carry the same
       codes. ``sync`` is not offered. The application counts as a desktop
       named after the Inbox; until it declares otherwise with ``hello``
       (``{"op": "hello", "contract": "1.2", "features": [...]}``, kept
       across restarts) it counts as a device of this Inbox's contract with
       every feature. The owner's switches of the class ``desktop``
       (:doc:`../topics/routing`), or of a device override for the Inbox's
       own AID, decide what it may read. In 1.3 the cursors and waiting
       reads (``wait_s``) of :doc:`../topics/sessions` apply; the query
       ``presence`` reports the desktop's presence as
       ``POST /v1/one/presence`` does.
   * - ``POST /v1/tasks/{id}/followup``
     - Starts the owner's messages held for an ended turn as a new task of
       the same thread. Returns ``id``; ``task_open`` while the task is
       open, ``nothing_held`` without held messages.
   * - ``POST /v1/tasks/{id}/cancel``
     - Cancels a task.
   * - ``GET /v1/routing``, ``POST /v1/routing``,
       ``POST /v1/routing/reset``
     - The routing policy (:doc:`../topics/routing`); ``POST`` takes a JSON
       merge patch.
   * - ``GET /v1/grants?all=1``, ``POST /v1/grants/revoke``
     - The grants in force (all with ``all=1``): scope grants and
       collaborator grants (``kind`` ``peer``); revoking one: ``{"id"}``.
   * - ``POST /v1/grants``
     - Makes a collaborator grant (:doc:`../topics/collaborators`):
       ``aid``, ``label``, ``threads``, ``may``, ``max_risk`` (0), and
       ``days`` or ``until``. Returns the grant; refused with
       ``bad_grant``, or ``node_unavailable`` without the node.

``GET /v1/status`` also names the contract version and features of the
Inbox (``contract``, ``features``).

.. _local-one:

ANet One (1.3)
==============

ANet One on this computer registers with the Inbox, publishes the projects
a device may start work in, takes the tasks that devices start and that
the owner's other computers delegate, publishes compact copies of its
sessions while a device may read them, and reports the presence of its
window. Every field not listed is ignored; every text is masked by the
Inbox's rules before it is stored. The tasks it takes are reported on with
the agent endpoints above (``/v1/agent/tasks/{id}/status``, ``say``,
``finish``), and the requests of their sessions are made with
``POST /v1/ask`` with ``task_id``.

.. list-table::
   :header-rows: 1
   :widths: 36 64

   * - Endpoint
     - Purpose
   * - ``POST /v1/one/hello``
     - Registers ANet One: ``{"version": "4.11.0"}``. From now on tasks
       started from devices and delegated subtasks are routed to it.
       Answers the status (below). Repeat at every start; harmless when
       repeated.
   * - ``GET /v1/one/status``
     - ``inbox`` (``aid``, ``name``, ``version``, ``contract``,
       ``features``), ``registered``, ``transcripts`` (a device may read
       transcripts: publish copies of sessions) and ``tool_output`` (a
       device may read tool output: include it). Read it at start and
       after every answer that reports a change of ``transcripts``.
   * - ``POST /v1/one/bye``
     - Unregisters ANet One (it is removed, or the owner turned the
       connection off). Tasks it has not taken go to the Inbox's other
       agents. Answers ``{"ok": true, "tasks": N}``, the number of tasks
       handed over.
   * - ``POST /v1/one/projects``
     - The projects and agent roles (body below). Replaces what was
       published before. Answers ``{"ok": true}``; refusals ``too_many``
       (more than 200 projects or 50 roles), ``bad_project``, ``bad_role``.
   * - ``GET /v1/one/work?wait=S``
     - Takes the oldest task routed to ANet One, waiting up to ``wait``
       seconds (at most 60) for one. Answers ``{"work": W}`` or
       ``{"work": null}``. The task becomes claimed; its devices receive the
       status *started*.
   * - ``POST /v1/one/work/{id}/session``
     - The session that works on a task taken with ``work``:
       ``{"workspace": WS, "session": ID}``. Answers the session reply
       (below). Refusals ``unknown_task`` (not a task routed to ANet One),
       ``bad_session``.
   * - ``POST /v1/one/sessions``
     - Creates or updates a session (body below). Answers the session
       reply. Refusals ``bad_session``, ``bad_state``, ``unknown_task``.
   * - ``POST /v1/one/sessions/{key}/entries``
     - Adds, changes and removes entries of the session's copy (body
       below). Answers the session reply with ``stored``. Refusals
       ``unknown_session``, ``bad_epoch``, ``bad_entry``, ``too_many``
       (more than 200 entries and removals in one call); a body over
       16 MiB is refused with status 413 and ``too_large``.
   * - ``POST /v1/one/sessions/{key}/delete``, ``DELETE /v1/one/sessions/{key}``
     - Deletes the session with its copy; its turns remain as tasks
       without a session. Answers ``{"ok": true}``; ``unknown_session``.
   * - ``POST /v1/one/presence``
     - The desktop's presence: ``{"visible": B, "focus": ID}`` (``focus``:
       a task id or session key, or empty). Answers ``{"ok": true, "time":
       T}``; ``bad_focus``. Report when the window is shown, hidden or
       shows another task, and at least every 60 seconds while visible.
       The desktop's presence decides where notices alert
       (:ref:`presence-routing`); it does not make the owner count as
       present for requests, since a window may stay on screen after the
       owner has left. Report the owner's own presence with
       ``POST /v1/presence`` when it is known (for example from input at
       the computer).

Work
----

A work item ``W`` has:

.. list-table::
   :widths: 18 82

   * - ``id``
     - The task's id. Report on it with ``/v1/agent/tasks/{id}/…``.
   * - ``kind``
     - ``new`` (started from a device) or ``delegate`` (from another
       computer).
   * - ``title``, ``text``
     - The title, and the owner's instruction or the delegation's brief.
   * - ``project``, ``role``
     - The keys ANet One published; ``project`` empty for the folder
       *ANet Tasks*.
   * - ``from``
     - The name of the device, or of the computer that delegated.
   * - ``parent_title``
     - For ``delegate``: the title of the delegating task.
   * - ``notify``
     - For ``delegate``: whether the delegating agent wants to be woken by
       the result. The result is returned in any case.
   * - ``thread``, ``created``
     - The task's thread and creation time.

Projects
--------

.. code-block:: json

   {"projects": [
      {"id": "p-web", "name": "Website", "opened": 1796800000},
      {"id": "p-tasks", "name": "ANet Tasks", "tasks": true}],
    "roles": [{"id": "writer", "name": "Writer"}]}

``id`` is a key of at most 64 characters of ``[A-Za-z0-9._:-]``, distinct
within the list; ``name`` is shown to the owner (at most 64 bytes; spaces
are collapsed); ``opened`` is when the project was last opened (Unix
seconds); ``tasks`` marks the folder *ANet Tasks*, at most one. Paths are
never published. The query ``projects`` lists the folder and the projects
opened within 30 days.

Sessions
--------

A session is named by ANet One's workspace key and session id, each a
token of at most 128 characters of ``[A-Za-z0-9._:-]``; the Inbox derives
its session key from them (the key is stable). The body of
``POST /v1/one/sessions``:

.. list-table::
   :widths: 18 82

   * - ``workspace``, ``session``
     - The session.
   * - ``title``
     - Its title (first line, masked, at most 120 bytes).
   * - ``label``
     - The project's name, shown instead of a directory.
   * - ``state``
     - ``working``, ``waiting``, ``idle`` or ``ended``.
   * - ``outcome``
     - With ``idle`` or ``ended`` only: ``done``, ``failed`` or
       ``cancelled``, the outcome of the session's work. A parent's
       ``children`` counts a child by it; without it, by the outcome of the
       child's linked task, else as done. Refusal ``bad_state``.
   * - ``agent``
     - The agent's name (default: the Inbox's agent name).
   * - ``parent``
     - ``{"workspace", "session"}`` of the session this one is a subtask
       of. The latest task of the parent becomes the parent of this
       session's task.
   * - ``task``
     - The Inbox task of the session's latest turn (from ``work`` or
       ``POST /v1/agent/tasks``). It becomes a turn of the session.

The session reply:

.. list-table::
   :widths: 18 82

   * - ``session``, ``ref``
     - The session key and its global reference (``<Inbox AID>/<key>``).
   * - ``epoch``, ``rev``
     - The session's cursor (:ref:`cursor`).
   * - ``transcripts``
     - A device may read transcripts: keep publishing entries. When false,
       stop; the Inbox has deleted the copy.
   * - ``tool_output``
     - Include tools' output in entries.
   * - ``full``
     - The Inbox holds no copy that further entries could continue: send
       every entry of the session with ``full`` true.
   * - ``stored``
     - For ``entries``: the number of changes stored.

Entries
-------

.. code-block:: json

   {"epoch": "a1", "full": false,
    "entries": [
      {"seq": 21, "at": 1796800300, "turn": 3, "role": "agent", "text": "All tests pass now.", "rev": 41},
      {"seq": 22, "at": 1796800301, "turn": 3, "role": "tool",
       "tool": {"id": "c7", "name": "Bash", "label": "make check", "state": "done"},
       "input": "{\"command\":\"make check\"}", "output": "ok", "rev": 44}],
    "removed": [9]}

``epoch`` is ANet One's numbering of the session's entries (a token of at
most 32 characters); a new epoch requires ``full``. ``full`` replaces the
copy with the entries sent (send them in calls of at most 200; the first
with ``full``, the following without; a call's body is at most 16 MiB,
so clip each detail to 16 KiB before sending). Each entry is an entry of contract
1.2 (:ref:`sessions`): ``seq`` (positive, stable within the epoch),
``at``, ``turn``, ``role`` (``user``, ``agent``, ``tool``, ``event``),
``text`` and ``cut``, ``tool`` (``id``, ``name``, ``label``, ``state``:
``running``, ``done``, ``error``, ``denied``; required for ``tool``) and
``sub``; and its detail: ``input``, ``diff``, ``output`` with
``input_cut``, ``diff_cut``, ``output_cut``. ``rev`` is ANet One's own
revision of the entry: an entry whose ``rev`` is not newer than the one
stored, or whose content is unchanged, is ignored, so that publishing again
is harmless. ``removed`` lists the ``seq`` of entries removed.

The Inbox masks every text by the rules it applies to Claude Code
transcripts: secrets in every text and detail, and, for a tool whose
``input`` writes to a file that holds credentials (``file_path``,
``notebook_path`` or ``path`` naming, for example, ``.env`` or a key
file), what it writes, with the ``diff`` dropped and the ``output``
replaced by the mask. It masks again when a device reads the copy, so that
switching masking on also covers what was stored before (and every
device's cursor is reset, :ref:`cursor`). It keeps at most 4,000
characters of a text and 16 KiB of each detail (marking them cut), keeps
``output`` only while ``tool_output`` is true, and gives every change the
session's next revision. While ``transcripts`` is false it stores nothing
and deletes what it holds.

.. _local-computers:

Computers and delegations (1.3)
===============================

.. list-table::
   :header-rows: 1
   :widths: 36 64

   * - Endpoint
     - Purpose
   * - ``GET /v1/computers``
     - The owner's other computers: ``computers``, each with ``aid``,
       ``name``, ``via`` (``upstream``: an Inbox this one joined as a
       desktop; ``device``: a desktop of this Inbox's group), ``accept``
       (this computer accepts work from that computer's agents),
       ``takes`` (that computer takes subtasks: an upstream, or a desktop
       that declared ``delegate``) and ``last_seen``.
   * - ``POST /v1/computers/accept``
     - The switch *accept work from agents on* a computer:
       ``{"computer": NAME_OR_AID, "accept": B}``. Off by default. Answers
       the computer; ``unknown_computer``.
   * - ``POST /v1/computers/projects``
     - *Run on*: the projects of a computer whose Inbox this one joined,
       answered by that computer: ``{"computer": NAME_OR_AID}``. Answers
       the computer's projects (below). Refusals ``unknown_computer``,
       ``ambiguous_computer``, ``not_owner`` (a collaborator's computer,
       when no computer of the owner's has the name), ``not_supported`` (a
       computer that joined this Inbox, or an Inbox older than 0.4, which
       does not declare contract 1.3 with ``start``), ``timeout`` and
       ``unreachable`` (the computer did not answer within 20 seconds),
       ``refused`` (the computer refused the query, with its reason).
   * - ``POST /v1/computers/tasks``
     - *Run on*: starts a task on that computer with ``task.op`` ``new``
       (body below). Answers the start (below), whose ``state`` is
       ``accepted``, ``refused`` (with the computer's ``reason``) or
       ``queued``. A repeated ``id`` answers the outcome known here and
       sends nothing. Refusals made here: those of ``POST
       /v1/computers/projects``, ``ambiguous_computer`` (two of the
       owner's computers have the name; give the AID), ``bad_text``
       (empty, or over 4,000 characters), ``bad_id``, ``bad_project``,
       ``bad_role`` (not a key of at most 64 characters of
       ``[A-Za-z0-9._:-]``), ``too_large`` (the message over 16 KiB),
       ``cancelled`` (the request ended before the task was sent; nothing
       was sent).
   * - ``POST /v1/delegations``
     - Delegates a subtask (body below). Answers the delegation, state
       ``sent``. A repeated ``id`` answers the existing delegation and
       sends nothing. Refusals ``unknown_computer``, ``not_supported`` (the
       computer's Inbox is older than 0.4), ``bad_brief`` (empty),
       ``too_large`` (brief over 12 KiB, or the message over 16 KiB),
       ``bad_id``, ``bad_session`` (neither ``parent`` nor ``session``, or
       a session not published here), ``unknown_task``, ``one_hop`` (the
       delegating task or session was itself delegated here).
   * - ``GET /v1/delegations?since=REV&limit=N&wait=S``
     - The delegations changed after the revision ``since``, in order of
       revision, at most ``limit`` (default 100, at most 200), waiting up
       to ``wait`` seconds (at most 60) for a change. Answers
       ``delegations``, ``rev`` (the cursor for the next call) and
       ``more``.
   * - ``GET /v1/delegations/{id}``
     - One delegation; ``unknown_request``.
   * - ``POST /v1/delegations/{id}/cancel``
     - Cancels a delegation: the other computer is asked to cancel the
       task; a delegation not yet accepted ends as ``cancelled`` at once.
       Refused with ``task_ended`` when it has ended.

The computer's projects (``POST /v1/computers/projects``):

.. code-block:: json

   {"computer": {"aid": "bafy…", "name": "Server", "via": "upstream",
                 "accept": false, "takes": true},
    "version": "0.4.0", "contract": "1.3",
    "features": ["ask", "result", "status", "task", "start", "delegate"],
    "app": "anet-one",
    "projects": [{"id": "p-tasks", "name": "ANet Tasks", "tasks": true},
                 {"id": "p-web", "name": "Website", "opened": 1796790000}],
    "roles": [{"id": "writer", "name": "Writer"}]}

``version``, ``contract`` and ``features`` are those the computer gave in
its last answer to ``hello``. ``app``, ``projects`` and ``roles`` are its
answer to the query ``projects`` (:ref:`start-task`): ``app`` is empty when
ANet One does not take new tasks there, and the lists are then empty.

The body of ``POST /v1/computers/tasks``:

.. code-block:: json

   {"id": "m-r7q2xw7d4ha5zek3m", "computer": "Server",
    "text": "Fix the broken link on the home page",
    "project": "p-web", "role": "writer", "title": "Broken link"}

``id`` is optional: the caller's id for the start (at most 23 characters
of ``[A-Za-z0-9._:-]``), which becomes the message's and the task's id. A
caller that did not get an answer (its own deadline passed, or the Inbox
restarted) repeats the request with the same ``id``; the task is then not
sent again, and the answer is the outcome known here. Without ``id`` the
Inbox chooses one. ``project`` and ``role`` are optional keys from the
computer's projects (without ``project`` the task runs in its folder *ANet
Tasks*); ``title`` is optional and defaults to the text's first line. The
answer:

.. code-block:: json

   {"id": "m-8f2k4w0q1z", "computer": {"aid": "bafy…", "name": "Server",
    "via": "upstream", "accept": false, "takes": true},
    "state": "refused", "reason": "unknown_project",
    "message": "The project is not available on Server."}

``id`` is the message's id, which is also the task's id on the other
computer and in the mirror (``GET /v1/upstreams/{aid}/tasks/{id}``).
``state`` is ``accepted`` (the computer started the task), ``refused``
(``reason`` gives the computer's code: ``unknown_project``,
``unknown_role``, ``not_owner``, or the node's reason) or ``queued`` (the
computer did not answer within 20 seconds: the message goes through the
delivery queue, the computer starts the task once, and its answer is
recorded in the mirror). ``message`` is a short explanation in English for
display; an application shows its own sentence for ``reason``. Once the
task is recorded here, the Inbox waits for the computer's answer even if
the caller leaves, so the outcome is always recorded. A refused task ends
in the mirror as ``failed``, and its result is a sentence in the Inbox's
language, such as "The project is not available on Server.", never the
code. See :ref:`run-on`.

.. important::

   ``POST /v1/computers/tasks`` acts for the owner: the other computer
   takes the task as one started by the owner at one of its desktops. Only
   the owner's own action in the owner's application calls it. It is not
   offered to agents as a tool, and an application does not call it for
   work an agent asks for; agents hand work to another computer with
   ``POST /v1/delegations`` (``task.op`` ``delegate``), which that computer
   accepts only where the owner turned on *accept work from agents on*
   this computer, and only for one hop. Like every endpoint of the local
   interface, it relies on the socket being reachable only by the owner's
   own account.

The body of ``POST /v1/delegations``:

.. code-block:: json

   {"id": "d-0001", "computer": "Server", "title": "Check the figures",
    "brief": "Compare the figures with last quarter.",
    "project": "p-fin", "role": "analyst", "notify": true,
    "parent": "t-parent",
    "session": {"workspace": "ws-1", "session": "sess-1"}}

``id`` is optional (1–23 characters of ``[A-Za-z0-9._:-]``; by default the
Inbox chooses one); ``computer`` is a name or AID from
``GET /v1/computers``; ``title`` defaults to the brief's first line;
``project`` and ``role`` are keys of the other computer's projects;
``notify`` defaults to true; ``parent`` is the delegating task of this
Inbox and ``session`` the delegating ANet One session, published before
with ``POST /v1/one/sessions``. At least one of them is required: the rule
of one hop is checked on them (a task or session that runs work delegated
from another computer does not delegate again).

A delegation has ``id``, ``target`` (the other Inbox's AID), ``title``,
``brief_hash`` (the first 16 bytes of the brief's SHA-256, hexadecimal;
the message with the brief is kept only while the delegation is ``sent``,
to send it again, and deleted when it leaves that state), ``project``, ``role``, ``notify``,
``parent_task``, ``parent_session`` (session key), ``state`` (``sent``,
``accepted``, ``refused``, ``done``, ``failed``, ``cancelled``,
``unstarted``), ``reason`` (for ``refused`` and ``unstarted``: the other
computer's refusal, or ``unreachable``), ``remote_task`` (the task's id on
the other computer), ``step`` (its latest progress), ``result`` (its
result text), ``created``, ``updated`` and ``rev``. See
:ref:`delegation`.
