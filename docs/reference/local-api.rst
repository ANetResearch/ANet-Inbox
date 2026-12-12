=========
Local API
=========

The Inbox serves HTTP with JSON bodies on the Unix socket
``~/.anet-inbox/run/inbox.sock``. The socket is readable and writable by its
owner only; there is no other authentication. Errors are answered with
status 422 and ``{"error": "<code>", "message": "<text>"}``.

Parameters named ``wait`` are seconds to wait for a change before the
answer.

.. list-table::
   :header-rows: 1
   :widths: 36 64

   * - Endpoint
     - Purpose
   * - ``GET /v1/status``
     - Node, devices, pending requests, delivery queue.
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
     - Finishes a task.
   * - ``GET /v1/messages?thread=T&after=SEQ&limit=N&wait=S``
     - Messages, oldest first.
   * - ``GET /v1/devices``, ``POST /v1/devices``,
       ``POST /v1/devices/remove``
     - The device group.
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
     - ``state``, ``text``, ``agent``.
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
       own AID, decide what it may read.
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
