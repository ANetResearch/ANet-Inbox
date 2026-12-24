============
Contract 1.3
============

The contract is the set of capability calls that ANet Card, ANetHi, the
desktop applications and every ANet Inbox exchange through their anet nodes.
It is versioned as a whole; this page describes version 1.3, which extends
versions 1.0, 1.1 and 1.2 without changing them (:ref:`versions`).
:doc:`sessions` describes the live parts of 1.3 in detail. The Go
package ``github.com/ANetResearch/ANet-Inbox/contract`` implements it, the
JSON Schemas ``contract/schema/message.schema.json``,
``contract/schema/query.schema.json`` and
``contract/schema/session.schema.json`` describe the message and query
objects and the answers of the session queries, and the test vectors in
``contract/vectors`` fix the behaviour for other implementations.

.. _versions:

Versions
========

Version 1.1 adds optional fields and new operations only. Every message
that is valid in 1.0 is valid in 1.1, and an Inbox sends a receiver of
version 1.0 only what version 1.0 defines: the fields of 1.1 are removed or
the message is converted, as :ref:`shaping` describes. Today's card
firmware, ANet Local and ANet One continue to work unchanged.

A receiver ignores fields it does not know. A 1.0 receiver refuses an
unknown value in an enumerated field of 1.0 (``kind`` excepted, which falls
back to ``text``); the enumerations that 1.1 introduces (``task.app``,
``status.ev``, ``ask.form``, ``answer.via``) are tolerant: an unknown value
counts as absent, and an unknown ``via`` counts as a surface away from the
application.

Version 1.2 (ANet Inbox 0.3.2) again adds optional fields and new
operations only: the sessions of the agents on the Inbox's computer, the
turns of each session with the owner's prompt, compact transcripts, and the
resumption of an ended session from a device (:ref:`sessions`). A receiver
of 1.0 or 1.1 receives exactly what it received before: the fields of 1.2
reach only receivers that declared 1.2 and the feature ``session``.

Version 1.3 (ANet Inbox 0.4.0) again adds optional fields and new
operations only: cursors and waiting reads for the session queries, the
owner's presence, subtasks, starting a task in a project from a device,
and delegation between the owner's computers (:doc:`sessions`,
:ref:`start-task`, :ref:`delegation`). Receivers of 1.0 to 1.2 receive
exactly what they received before: the fields of 1.3 reach only receivers
that declared 1.3 and the feature that names them. The Inbox's
``message.send/1`` and ``inbox.query/1`` keep their names and limits.

A device states its version with the query ``hello`` (:ref:`query`) or the
field ``contract`` of its pairing entry. A device that has stated none is
treated as version 1.0. The answer to ``hello`` names the Inbox's version in
``inbox.contract``; the version in effect between the two is the lower of
the device's and the Inbox's (``contract.Agreed``). A device of 1.2 that
pairs with an Inbox of 1.1 therefore uses 1.1, and the features of 1.2 it
declared count only where both sides implement 1.2; likewise the features
of 1.3 count only where both sides implement 1.3 (``contract.Honoured``;
the cases are in ``contract/vectors/hello.json``).

Capabilities
============

``message.send/1``
    Carries every message, in both directions. Cards, phones, desktops and
    Inbox nodes provide it.

``inbox.pair/1``
    Adds devices to the owner's device group of an Inbox. Public only while a
    pairing window is open.

``inbox.query/1``
    Lets owner devices read the agents, pending requests and tasks, messages
    and devices of an Inbox, declare what they handle, and fetch their
    messages (:ref:`query`). Offered to the peers on the node's allow list;
    the Inbox answers only devices of its group, and registrars only for
    ``hello``.

A request and its answer are two separate ``message.send/1`` calls. The anet
daemon does not forward follow-up messages inside a task to the provider of a
capability, so the contract never relies on them.

Calls
=====

The arguments of ``message.send/1`` are one JSON object, the *message*. A
voice message attaches its audio as the call's file ``<id>.ul``. The provider
answers with one JSON object, the *acknowledgement*, which the daemon returns
to the caller as the result of the call:

.. code-block:: json

   {"id": "n-xa7trslj3rfakzlx", "state": "delivered"}

A provider that cannot accept a call answers with an error code instead
(HTTP 4xx with ``{"error": "<code>"}``): ``bad_id``, ``bad_kind``, ``bad_text``,
``bad_ask``, ``bad_answer`` and the other codes of :ref:`validation`, or
``not_owner`` when a caller outside the device group sends a kind reserved to
it.

Receivers ignore fields they do not know, and treat an unknown kind as
``text``.

Message
=======

.. list-table::
   :header-rows: 1
   :widths: 14 10 76

   * - Field
     - Type
     - Meaning
   * - ``id``
     - string
     - Unique per sender: 1–23 characters of ``[A-Za-z0-9._:-]``. A repeated
       id is acknowledged again and not processed twice.
   * - ``kind``
     - string
     - One of the kinds below.
   * - ``at``
     - integer
     - Sending time, Unix seconds.
   * - ``text``
     - string
     - UTF-8, at most 4000 characters; devices store less (see
       :doc:`devices`).
   * - ``reply_to``
     - string
     - The id of the message this one refers to.
   * - ``thread``
     - string
     - Conversation within the Inbox, 1–32 characters of
       ``[A-Za-z0-9._:-]``. Default ``agent``.
   * - ``agent``
     - string
     - Display name of the agent, at most 32 bytes.
   * - ``pri``
     - integer
     - 0 silent (stored only), 1 normal (default), 2 urgent (wakes the
       device and vibrates).
   * - ``title``
     - string
     - Short title. Devices without details fold it into the text.
   * - ``voice``
     - object
     - ``{"fmt": "mulaw", "rate": 16000, "ms": <length>}`` for kind
       ``voice``.
   * - ``task``, ``status``, ``result``, ``ask``, ``answer``, ``close``,
       ``read``
     - object
     - The object of the kind of the same name. In 1.1, ``task`` also
       describes the task that a ``status``, ``result``, ``ask`` or ``text``
       is about (:ref:`task-object`).
   * - ``resume``
     - boolean
     - 1.2: a ``text`` to a turn of an ended session resumes the session
       (:ref:`resume`).

Kinds
=====

``text``
    A message. Always understood.

``notice``
    A message from an agent or a system that needs no reply. Always
    understood.

``voice``
    A voice message: µ-law, 16 kHz, mono, attached as ``<id>.ul``; ``text``
    holds its transcript when there is one. A device sends a voice message
    to an Inbox as its transcript, without the audio: anet 0.3.9 accepts a
    capability's files only in the exact number its file rule sets, and the
    Inbox's ``message.send/1`` has no file rule so that calls without files
    are accepted. A voice message without a transcript does not start a
    task: the acknowledgement has ``task`` set to ``refused`` and ``reason``
    to ``no_transcript``, and the sender receives a notice that asks for the
    instruction in writing.

``quick``
    One of the device's quick replies.

``task``
    An instruction from an owner device to the agents of an Inbox. Optional
    object ``task``: ``trust`` (0–3), ``due`` (Unix seconds), ``ctx``
    (context references), and ``op: "cancel"`` with ``reply_to`` to cancel a
    task. Version 1.3 adds ``op: "new"`` with ``project`` and ``role``
    (keys of at most 64 characters of ``[A-Za-z0-9._:-]``) and an optional
    ``title`` to start a task in a project (:ref:`start-task`), and ``op: "delegate"`` with ``title``,
    ``brief`` (at most 12 KiB), ``project``, ``role``, ``notify``,
    ``parent``, ``ref`` and ``parent_title``, sent by one of the owner's
    Inboxes to another (:ref:`delegation`). Any other ``op`` is refused with
    ``bad_task``; ``new`` needs ``text`` (``bad_text``) and ``delegate`` a
    ``brief`` (``bad_task``).

    A ``text``, ``voice`` or ``quick`` message whose ``reply_to`` names a
    task, or a message about a task, is the owner's input for that task's
    agent; the acknowledgement has ``task`` set to ``input``. When the task
    has ended, the message starts a follow-up task (acknowledged as
    ``accepted``), or is refused with ``task_ended`` when the owner has
    switched follow-ups off (:doc:`routing`).

``ask``
    A request for a decision; see :doc:`requests`. Object ``ask``:

    .. list-table::
       :widths: 14 86

       * - ``type``
         - ``approval``, ``choice`` or ``context``.
       * - ``risk``
         - 0 low, 1 medium, 2 high.
       * - ``kind``
         - ``p0raw`` when raw private content would leave the owner; treated
           as high risk.
       * - ``category``
         - ``read``, ``exec``, ``write``, ``delete``, ``send``, ``calendar``,
           ``files``, ``pay`` or ``other``.
       * - ``expires``
         - Unix seconds. At most 24 hours after ``at``.
       * - ``options``
         - 2–8 non-empty strings. Option 0 of an approval allows.
       * - ``deny``
         - Index of the option that denies. Required; for an approval it is
           not 0.
       * - ``scopes``
         - Scopes an allowing answer may take: ``once``, ``task``,
           ``timed``, and in 1.2 ``session`` (the same tool for the rest of
           the agent session; at most medium risk). High risk allows
           ``once`` only.
       * - ``reason``, ``detail``, ``preview``
         - Text for devices that show details.
       * - ``form``
         - 1.1: ``confirm``, ``plan``, ``question``, ``multi``,
           ``questions`` or ``elicitation`` (:ref:`forms`).
       * - ``free``
         - 1.1: the longest free-text answer in bytes (at most 2000); 0
           for none. Forms ``question``, ``multi`` and ``elicitation``.
       * - ``multi``
         - 1.1: ``{"min", "max"}``, how many options a multi-select answer
           names (form ``multi``).
       * - ``questions``
         - 1.1: one to four questions (form ``questions``), each with
           ``text``, ``header`` (at most 12 characters), ``options`` (two to
           four, each ``{"label", "desc"}``), ``multi`` and ``free``.
       * - ``default``
         - 1.1: the option the agent applies when it ends the request
           itself.
       * - ``src``
         - 1.1: where the request comes from: ``hook:claude``, ``anet-one``,
           ``mcp``, ``cli``.
       * - ``quiet``
         - 1.1: deliver without an alert (the owner's quiet hours).

``answer``
    Decides the ask named by ``reply_to``. Object ``answer``: ``choice``,
    ``scope`` (default ``once``), ``until`` (for ``timed``), ``hold`` (the
    device confirmed a press and hold), ``auth`` (``none`` or ``device`` for
    Face ID, Touch ID and Windows Hello), ``text``. Version 1.1 adds
    ``choices`` (the options of a multi-select), ``values`` (for the form
    ``questions``: per question, the labels chosen or the free text) and
    ``via`` (the surface that answered: ``app``, ``notification``,
    ``widget``, ``watch``, ``live-activity``, ``card``, ``panel``,
    ``remote-control``). In 1.0 ``choice`` is required; in 1.1 an answer
    may carry free text, ``choices`` or ``values`` instead.

    In 1.2 ``scope`` may be ``session``: the Inbox then answers later
    permission requests of the same agent session for the same tool without
    asking (for Bash, the same command), until the session ends. Only a
    device of 1.2 with ``session`` may give it, from the application. The
    ``text`` of an answer that denies an approval is the owner's note; the
    Inbox passes it to the agent with the denial (at most 500 bytes).

    The acknowledgement of an answer carries the arbitration:
    ``accepted`` (boolean), and when it is false, ``reason`` (``closed``,
    ``expired``, ``needs_hold``, ``scope_not_allowed``, ``bad_choice``,
    ``unknown_request``, and in 1.1 ``remote_surface``, ``text_required``,
    ``bad_values``, ``text_too_long``) with ``by`` and ``choice`` of the
    answer that decided the request. :doc:`requests` describes each
    reason.

``close``
    Tells a device that an ask it holds is no longer open. ``reply_to`` names
    the ask; object ``close``: ``reason`` (``answered``, ``expired``,
    ``cancelled``, ``superseded``), ``by`` (the device that answered) and
    ``choice``.

``status``
    Progress of the task named by ``reply_to``: ``state`` (``queued``,
    ``running``, ``waiting``, ``done``, ``failed``, ``cancelled``), ``step``,
    ``n``, ``of``. Version 1.1 adds ``ev``, the lifecycle event
    (``started``, ``step``, ``milestone``, ``waiting``, ``resumed``),
    ``pct`` (0–100) and, with ``waiting``, ``ask``: the request the task
    waits for. A status without ``ev`` is a milestone, or ``waiting`` when
    its state is ``waiting``.

``result``
    Ends the task named by ``reply_to``: ``state`` (``done``, ``failed``,
    ``cancelled``) and ``more`` (true when the text was shortened for the
    receiving device).

``read``
    Marks the messages of a thread as read up to ``upto``. The Inbox passes
    a read mark on to the owner's other devices that declared ``read``, so
    that a message read on one device is shown as read on the others.

Features
========

``text`` and ``notice`` are always understood. A device declares the other
kinds it handles when it is paired, and an Inbox never sends a device a kind
it did not declare:

``ask``
    Shows asks, answers them and handles ``close``. A device without it
    receives an ask as a notice that names the request.

``result``
    Shows results. A device without it receives a notice that starts with
    the outcome.

``status``
    Shows task progress. A device without it receives none.

``read``, ``context``, ``voice``
    Read marks, context requests (phones), voice attachments from the Inbox.

``task`` (1.1)
    Reads the task object, and receives the owner's texts to a task sent
    from the owner's other devices (a copy without ``agent``).

``question``, ``multi`` (1.1)
    Answers the forms ``question``, ``questions`` and ``elicitation`` with
    free text and values, and ``multi`` with several options.

``pull`` (1.1)
    Fetches its messages with the query ``sync`` instead of receiving
    calls. The Inbox never calls such a device with a message; a phone of
    1.1 with ``pull`` may receive the wake described in :ref:`wake`.

``quiet`` (cards)
    Shows a request marked ``quiet`` without an alert: no sound, and the
    screen stays as it is. A card without it would alert, so during quiet
    hours with ``asks`` ``quiet`` it receives the request when the quiet
    hours end instead (:doc:`routing`). Card firmware 0.6.0 and later.

``question.voice`` (cards)
    Answers the form ``question`` with free text that the owner speaks on
    the device: the device receives such a question with ``form`` and
    ``free`` (bounded by its text limit), and answers with ``answer.text``,
    the transcript. Other question forms reach it as before. Card firmware
    0.6.0 and later.

``session`` (1.2)
    Reads the session fields of the task object (``session``, ``turn``,
    ``prompt``, ``origin``), may answer with the scope ``session``, and may
    call the queries ``sessions`` and ``session``.

``transcript`` (1.2)
    May call the queries ``transcript`` and ``entry``. The Inbox answers them
    only when the owner's switch ``transcripts`` is on for the device.

``resume`` (1.2)
    May send a ``text`` that resumes an ended session (:ref:`resume`).

``live`` (1.3)
    Cursors and waiting reads of the queries ``transcript``, ``session``
    and ``sessions`` (:ref:`cursor`, :ref:`waiting-reads`).

``presence`` (1.3)
    May call the query ``presence`` (:ref:`presence`).

``subtasks`` (1.3)
    Reads the subtask fields of the task object and of sessions
    (:ref:`subtasks`), and may call ``sessions`` with ``roots``.

``start`` (1.3)
    May start a task in a project with ``task.op`` ``new`` and call the
    query ``projects`` (:ref:`start-task`).

``delegate`` (1.3)
    Takes subtasks delegated with ``task.op`` ``delegate``
    (:ref:`delegation`). Declared by an Inbox of 1.3 that joins another
    Inbox's group as a desktop; not by devices.

Cards declare none of the features of 1.2 and 1.3. ANetHi and ANet One
declare the three features of 1.2; ANetHi 1.3 adds ``live``,
``presence``, ``subtasks`` and ``start``.

Results and notices sent to cards are reduced to plain text: code fences,
headings, emphasis and backquotes are removed, list items are joined with
``·``, and lines are joined with spaces.

.. _wake:

Waking a phone that fetches
===========================

A phone that fetches its messages (``pull``) is not called with them. So
that a request or an alerting message reaches it before its next scheduled
fetch, the Inbox may send the phone's node one ``message.send/1`` call
whose arguments carry no content. They are exactly these bytes, without
whitespace and in this order::

   {"kind":"wake","n":<n>}

``<n>`` is a positive decimal integer without sign, leading zeros,
fraction or exponent. It counts the wakes sent to that phone, starting at
1 and increasing by one with each wake, and is kept while the phone stays
in the group; removing the phone resets it. The call has no ``id``, ``at``,
``text``, ``thread`` or file, and the identifier of the anet message that
carries it (``inbox-wake-`` followed by random characters) is not part of
the arguments.

``wake`` is not a kind of message: it is valid only in this call, which an
Inbox sends only to devices of kind ``phone`` that declared contract 1.1
or later and ``pull``. A device of 1.0, a card, a desktop and any device
that receives calls never receive it. A phone that receives it:

* fetches with ``sync`` when it can; it does not show, store or forward
  the call, which holds nothing to show;
* may ignore ``n``, or use it only to drop a wake whose ``n`` is not
  greater than the last one seen; ``n`` says nothing about what waits;
* answers the call in any way; the Inbox does not read the answer, does
  not repeat the call (it waits up to 20 seconds for the node to accept
  it), and records a failure only in its log.

When a wake is sent is the routing policy's choice (:ref:`phone-wake`).

.. _task-object:

The task object
===============

In version 1.1 a ``status``, ``result``, ``ask`` or ``text`` about a task
carries the object ``task`` with:

.. list-table::
   :widths: 14 86

   * - ``title``
     - The task in one line, at most 120 bytes.
   * - ``app``
     - The application of the agent: ``claude-code``, ``anet-one``,
       ``mcp``, ``cli``, ``scheduler``.
   * - ``from``
     - The name of the device that submitted the task, if a device did.
   * - ``host``
     - The name of the Inbox that owns the task.
   * - ``started``
     - Unix seconds.
   * - ``after``
     - The ended task this one follows up.

Only receivers with the feature ``task`` receive it. Version 1.2 adds, for
receivers of 1.2 with the feature ``session``:

.. list-table::
   :widths: 14 86

   * - ``session``
     - The opaque key of the agent session the task is a turn of: ``s-``
       followed by 16 characters of the lowercase base32 alphabet
       (``a``–``z``, ``2``–``7``), from HMAC-SHA256 under a secret the Inbox
       keeps over the application and the agent's session id. Stable for one
       session; the agent's own session id cannot be derived from it.
       Absent for tasks that are not turns of a session.
   * - ``turn``
     - The number of the turn in its session, from 1.
   * - ``prompt``
     - The turn's prompt after the Inbox's redaction rules, at most 1000
       bytes (cut at a character boundary, ending with ``…``). Only for a
       turn of origin ``owner``, and only where the owner's switch
       ``prompts`` allows it (:doc:`routing`); cards never receive it.
   * - ``origin``
     - ``owner``: a person typed the prompt. ``system``: the agent's
       harness injected it (for Claude Code, the notification of a
       background task that finished); the ``title`` of such a turn is
       *Background task finished* or the notification's summary, and its
       prompt is not sent.

Version 1.3 adds, for receivers of 1.3 with the feature ``subtasks``,
``parent`` (the parent task's id), ``ref`` (the global reference of the
task's session: ``<Inbox AID>/<session key>``, at most 96 bytes) and
``parent_title`` (the parent's title, at most 120 bytes); see
:ref:`subtasks`. The parameters of a task message (``project``, ``role``,
``brief``, ``notify``) never appear in the task object of a ``status``,
``result``, ``ask`` or ``text``.

.. _forms:

Request forms
=============

The field ``form`` of an ask (1.1) says how a device presents it. The
``type`` remains a type of 1.0, so that a receiver of 1.0 can still show
and answer the request.

``confirm``
    An approval that confirms an action (*Confirm*, *Cancel*).

``plan``
    An approval of a plan (*Approve plan*, *Keep planning*); at least
    medium risk.

``question``
    A choice among suggested answers, with free text when ``free`` is
    greater than 0. The last option declines (*Skip*).

``multi``
    A choice of between ``multi.min`` and ``multi.max`` options; the
    option named by ``deny`` declines and cannot be chosen with others.

``questions``
    One to four questions, answered together with ``values``.

``elicitation``
    Information an agent's tool asks for, answered in free text; the
    option named by ``deny`` declines.

.. _shaping:

Shaping for each receiver
=========================

An Inbox prepares every message for each receiver, by its kind, version,
features and limits (``contract.Shape``; the cases are in
``contract/vectors/shape.json``):

* a registrar receives nothing;
* the forms ``confirm`` and ``plan`` reach receivers of 1.0 as plain
  approvals;
* a ``question`` or ``elicitation`` with at least two options, and a
  ``multi`` with ``min`` 1, reach receivers without ``question`` or
  ``multi`` as single choices with the same options, so that an index
  means the same option everywhere; free text is dropped for them;
* the form ``questions``, and any request a receiver cannot hold, reach it
  as an urgent notice that a decision or an answer is wanted on another
  device;
* the fields of 1.1 of a request are removed for receivers of 1.0;
* a ``status`` reaches only receivers with ``status``, and its ``ev``,
  ``pct`` and ``ask`` only receivers of 1.1; a receiver without ``status``
  may receive a silent notice instead (*Started: …*, or the step), as the
  routing policy allows;
* a ``result`` reaches receivers without ``result`` as a notice that starts
  with the outcome;
* a ``close`` reaches only receivers with ``ask``;
* the task object reaches only receivers with ``task``, and its fields of
  1.2 only receivers of 1.2 with ``session``; ``prompt`` never reaches a
  card;
* the scope ``session`` is removed from the scopes of a request for
  receivers without ``session``;
* results, notices and texts for cards are reduced to plain text, and every
  message is fitted to the receiver's limits (:doc:`devices`).

Which receivers receive a message at all, with what priority and when, is
the owner's routing policy (:doc:`routing`).

.. _query:

Queries
=======

The arguments of ``inbox.query/1`` are one JSON object with ``op``:

``{"op": "agents"}``
    One entry per thread with ``thread``, ``name``, ``state`` (``idle``,
    ``working`` while a task is open, ``waiting`` while a request is open)
    and ``last_at``.

``{"op": "pending"}``
    ``asks`` (open requests, highest risk first, then the earliest expiry)
    and ``tasks`` (tasks that have not ended, oldest first).

``{"op": "messages", "thread": T, "before": S, "limit": N}``
    Messages, newest first, received before ``before`` (Unix seconds; 0 for
    the newest), at most 50 and at most 256 KB.

``{"op": "get", "id": ID}``
    One message.

``{"op": "devices"}``
    The device group: ``aid``, ``kind``, ``name``, ``last_seen``.

Version 1.1 adds:

``{"op": "hello", "contract": "1.2", "features": [...], "limits": {...}, "name": N}``
    The caller declares its version, the features it handles (they replace
    those declared before; features the contract does not define are
    dropped), its limits and its name. The highest risk it may allow
    (``limits.max_risk``) can only be lowered. A registrar declares for a
    device it registered by adding ``aid``. The answer has ``inbox`` (``aid``,
    ``name``, ``version``, ``contract``, ``features``), ``device`` (what the
    Inbox now records) and ``time``.

``{"op": "tasks", "state": S, "since": T, "limit": N}``
    Tasks the owner sees: ``state`` ``open`` (default), ``ended`` or
    ``all``; updated at or after ``since``; at most 50. Each entry has
    ``id``, ``thread``, ``title``, ``state``, ``app``, ``agent``, ``from``,
    ``after``, ``created``, ``updated``, ``progress``, ``result`` and
    ``waiting`` (its open requests).

``{"op": "task", "id": ID}``
    One task with its ``messages`` (oldest first), ``asks`` and ``inputs``
    (the owner's texts), within 256 KB: the oldest messages give way
    first.

``{"op": "sync", "since": CURSOR}``
    The messages queued for the caller after the cursor, in order, as
    ``messages``, with the next ``cursor`` and ``more``. For a device with
    ``pull``, the cursor it sends acknowledges every message received
    before it; messages not acknowledged are returned again. A request held
    during quiet hours is returned once it is due.

Version 1.2 adds the queries ``sessions``, ``session``, ``transcript`` and
``entry`` (:ref:`sessions`).

Version 1.3 adds:

``since`` as a cursor ``{"epoch": E, "rev": N}`` and ``wait_s`` (at most 15)
    For ``transcript``, ``session`` and ``sessions``: the changes after the
    cursor, waiting for one (:ref:`cursor`, :ref:`waiting-reads`). The
    answers carry ``epoch`` and ``rev``; ``transcript`` also ``removed``
    and ``reset``. A device holds one waiting read per query and session
    and four in all; a fifth is refused with ``wait_limit``.

``roots`` (``sessions``)
    Only sessions without a parent (:ref:`subtasks`).

``{"op": "presence", "visible": B, "focus": ID, "at": T}``
    What the owner sees on the device (:ref:`presence`).

``{"op": "projects"}``
    The projects and agent roles a device may start a task in
    (:ref:`start-task`). Passed through an upstream's query proxy.

An unknown ``op``, or a query of 1.2 or 1.3 from a caller that did not
declare its feature, is refused with ``bad_op``, an unknown message or task with
``unknown_request``, and a caller outside the device group, or a registrar
asking for anything but ``hello``, with ``not_owner``.

.. _validation:

.. _sessions:

Sessions and transcripts (1.2)
==============================

A session is one conversation of an agent on the Inbox's computer, such as
one Claude Code session, as the agent's hooks report it; each prompt starts
a turn, which is a task of the Inbox (:doc:`tasks`). The Inbox records
every turn, including a short one that ends before it would have been
shown: such a turn still does not alert, but the queries below list it.
The queries are open to the owner's devices of 1.2 that declared the
feature they need; every answer stays within 256 KiB. The answers are
described by ``contract/schema/session.schema.json``.

``{"op": "sessions", "state": S, "since": T, "limit": N}``
    The sessions, the most recently updated first: ``state`` ``open``
    (sessions with an open turn or an open request), ``recent`` (default:
    updated within seven days) or ``all``; updated at or after ``since``;
    at most 50. The answer has ``sessions`` and ``more``. Each session has:

    .. list-table::
       :widths: 16 84

       * - ``id``
         - The session key (:ref:`task-object`).
       * - ``thread``, ``app``, ``agent``
         - The thread of its turns, the application and the agent's name.
       * - ``host``
         - The name of the Inbox.
       * - ``label``
         - The base name of the session's working directory.
       * - ``title``
         - The first line of the session's first prompt of origin
           ``owner``, masked; else the agent's own title of the session.
       * - ``state``
         - ``working`` while a turn is open, ``waiting`` while a request of
           the session is open, ``idle`` after the last turn ended, and
           ``ended`` after the agent ended the session.
       * - ``started``, ``updated``
         - Unix seconds.
       * - ``turns``, ``task``
         - The number of turns, and the id of the latest.
       * - ``waiting``
         - The ids of the session's open requests.
       * - ``last``
         - ``prompt`` and ``reply`` of the latest turn (previews of at most
           300 bytes, masked; ``prompt`` as the switch ``prompts`` allows),
           ``step`` (the latest milestone, ``n/of text``), ``tool`` (the tool
           the agent ran most recently while a turn is open, ``Name:
           label``, at most 120 bytes, masked) and ``at``.
       * - ``transcript``
         - Whether the caller may call ``transcript`` for the session now.
       * - ``resumable``
         - Whether the caller may resume the session now (:ref:`resume`).

``{"op": "session", "id": ID, "before": N, "limit": N}``
    One session (``session``, as above) and its ``turns``, the newest
    first, numbered below ``before`` (0: from the newest), at most 50
    (default 20), with ``more`` when older turns exist. A turn has ``task``,
    ``n``, ``title``, ``prompt`` (origin ``owner``, as the switch
    ``prompts`` allows), ``origin``, ``state`` (``working``, ``waiting``,
    ``done``, ``failed``, ``cancelled``), ``started``, ``ended``,
    ``result`` (masked, at most 1500 bytes), ``steps`` (its milestones:
    ``step``, ``n``, ``of``, ``at``) and ``waiting``.

``{"op": "transcript", "session": ID, "before": SEQ, "after": SEQ, "limit": N}``
    A page of the session's compact transcript: by default the newest
    entries; with ``before``, the entries numbered below it; with
    ``after``, those numbered above it (``before`` and ``after`` exclude
    each other: ``bad_query``). At most 100 entries (``limit``), oldest
    first. The answer has ``entries``, ``first`` and ``last`` (the numbers of
    the page's first and last entry, 0 for an empty page) and ``more``:
    older entries exist for a page read backwards, newer ones for a page
    read with ``after``. When the entries would exceed 256 KiB, a page read
    backwards gives way at its oldest end and a page read forwards at its
    newest end, so that the next page continues where this one stops. An
    entry has:

    .. list-table::
       :widths: 16 84

       * - ``seq``
         - Its number in the session, from 1; stable.
       * - ``at``
         - Unix seconds.
       * - ``turn``
         - The turn it belongs to; absent before the first turn the Inbox
           recorded.
       * - ``role``
         - ``user`` (the owner's prompt), ``agent`` (the agent's text),
           ``tool`` (a tool call) or ``event`` (text the harness injected,
           as a short label such as *Background task finished* or
           *Command: /compact*).
       * - ``text``, ``cut``
         - For ``user``, ``agent`` and ``event``: the text, masked, at most
           4000 characters; ``cut`` when it was shortened.
       * - ``tool``
         - For ``tool``: ``id``, ``name``, ``label`` (masked, at most 120
           bytes) and ``state`` (``running``, ``done``, ``error``,
           ``denied``). Never the tool's output.
       * - ``sub``
         - The work of a subagent.

    :doc:`claude-code` describes how a Claude Code transcript is mapped.

``{"op": "entry", "session": ID, "seq": SEQ}``
    One entry in full: the fields of the entry, with ``text`` up to 16 KiB;
    for a tool call ``input`` (the tool's input as JSON, masked), ``diff``
    (for Edit, MultiEdit and Write, a unified diff built from the call's
    arguments) and ``output`` (masked, only when the owner's switch
    ``transcripts_tool_output`` is on), each at most 16 KiB. ``cut`` is
    true when any of them, or the text, was shortened; ``input_cut``,
    ``diff_cut`` and ``output_cut`` say which. What a tool writes to a file
    that holds credentials is withheld. An unknown ``seq`` is refused with
    ``unknown_request``.

The queries are refused with ``sessions_off`` when the owner's switch
``sessions`` is off for the caller, ``transcript_off`` when the switch
``transcripts`` is off for it, ``unknown_session``, and
``transcript_gone`` when the agent's transcript no longer exists.

The Inbox reads transcripts from the agent's own file when a device asks;
it keeps an index of where each entry's records are, never their content.

.. _resume:

Resuming a session (1.2)
========================

A device with ``resume`` resumes an ended session with a ``text`` whose
``reply_to`` names a turn of the session (the latest, ``task`` of the
session) and that carries ``"resume": true``. When a turn of the session is
still open, the text reaches it as any text does. Otherwise the Inbox
refuses it (acknowledgement ``task`` ``refused``) with:

* ``resume_off`` unless the owner's switch ``resume`` is on for the sender;
* ``session_busy`` while a process holds the session: the session has not
  ended and reported within the last ten minutes, or a run for it is going
  on;
* ``unknown_session`` when the Inbox cannot resume the session;
* ``no_agent`` when the agent cannot be started.

Else it starts the agent without a terminal on the session (Claude Code:
``claude -p --resume`` with the agent's session id, in the session's
working directory), with the text as the prompt; one run per session at a
time. The run's hooks open the session's next turn as usual, with ``from``
naming the device; its permission requests reach the devices like any
other. The acknowledgement has ``task`` ``accepted``, ``resumed`` true and
``task_id``, the id of the new turn, once its prompt is reported; without
``task_id`` when that takes longer than ten seconds. When the run ends
before its first turn, the device receives a notice that says why.

Validation
==========

An Inbox validates every message before it acts on it and refuses an
invalid one with one of these codes: ``bad_id``, ``bad_kind``, ``bad_at``,
``bad_text``, ``bad_thread``, ``bad_reply_to``, ``bad_agent``, ``bad_pri``,
``bad_voice``, ``bad_task``, ``bad_answer``, ``bad_ask``, ``bad_status``,
``bad_result``, ``bad_close``, ``bad_read``. ``contract/vectors/validate.json``
lists valid and invalid examples with their codes,
``contract/vectors/answer.json`` the arbitration of answers of 1.1 and 1.2
with each reason of refusal, and ``contract/vectors/hello.json`` the
negotiation of versions. Requests an Inbox creates for its own agents are checked
more strictly (``contract.CheckAsk``): a form must match its type, free
text belongs to the forms that take it, and a multi-select or a question
must offer what it names.

A valid ``task`` message of 1.3 may still be refused in its
acknowledgement (``task`` ``refused``) with one of these reasons:
``unknown_project``, ``unknown_role``, ``not_owner`` (a card, a registrar,
a collaborator), ``delegation_off`` (the receiving computer does not
accept work from the sender's agents), ``too_many`` (eight subtasks from
the same computer are open), ``one_hop`` (a delegation that names neither
the delegating task nor its session) and ``duplicate`` (the id names
another task).
``contract/vectors/shape.json`` shows what a receiver of each version
receives of a subtask's messages.

Pairing
=======

An Inbox shows a pairing text::

   anet-inbox:1;aid=<Inbox AID>;code=<code>;name=<name>;exp=<Unix seconds>

The code is 10 characters of the base32 alphabet; spaces and dashes are
ignored and letters are case-insensitive. The device calls ``inbox.pair/1``
with:

.. code-block:: json

   {
     "proof": "<base64url HMAC>",
     "devices": [
       {"aid": "<device AID>", "kind": "phone", "name": "iPhone",
        "features": ["ask", "result", "status", "voice"]}
     ]
   }

A pairing entry may also carry ``contract`` (1.1), the version the device
implements, and the reply names the Inbox's version in ``inbox.contract``.

The proof is HMAC-SHA256, keyed with the normalised code, over
``"anet-inbox-pair/1"``, a zero byte, the device AID, a zero byte and the
Inbox AID, encoded in base64url without padding. The code itself never
travels. ``devices[0]`` is the caller; further entries are devices that the
caller registers on the owner's behalf, such as the cards paired with a Mac.
A caller that only registers others, and has no conversation surface of its
own, declares the kind ``registrar``: it joins the group but receives no
messages.
The Inbox answers with ``{"ok": true, "inbox": {"aid", "name", "features"}}``.
