==========================================
Live sessions, presence and subtasks (1.3)
==========================================

Contract 1.3 lets a device follow the agents' sessions as they work,
instead of reading pages: it keeps a cursor of each transcript and of the
session list, asks for what changed after it, and may hold the question
open until something changes. It also lets a device report what the owner
is looking at, so that only one device alerts, and it shows how sessions
are divided into subtasks. This page describes these parts of
:doc:`contract`; the queries are those of :ref:`query` with the additions
below, and the answers are described by
``contract/schema/session.schema.json``.

The features that enable them are declared with ``hello``:

``live``
    The cursor (``since`` as an object) and waiting reads (``wait_s``) of
    the queries ``transcript``, ``session`` and ``sessions``; the answers
    carry ``epoch`` and ``rev``.

``presence``
    The query ``presence``; a waiting read also counts as presence.

``subtasks``
    The fields ``parent``, ``ref`` and ``parent_title`` of the task object,
    ``parent``, ``ref`` and ``children`` of a session, and ``roots`` of the
    query ``sessions``.

``start``
    Starting a task in a project (``task.op`` ``new``) and the query
    ``projects`` (:ref:`start-task`). An Inbox declares it too: another of
    the owner's computers reads it from ``hello`` before it starts work
    there (:ref:`run-on`).

A device of 1.2, or a device of 1.3 that did not declare a feature,
receives the answers of 1.2 unchanged.

.. _cursor:

Epochs and revisions
====================

Every session has an *epoch* and a *revision*. The revision counts every
change of the session: an entry added to its transcript, an entry changed
in place (a tool call that ended, a text masked once more), an entry
removed, a turn that started or ended, a request opened or closed, a
subtask that changed. Each change of an entry is stamped with the
revision at which it happened. The epoch names one numbering of the
session's entries; it changes only when the Inbox can no longer keep the
numbers, for example when the agent's transcript file was replaced by a
shorter one or the publisher of a copy started over. An epoch is ``e``
followed by eight characters of the lowercase base32 alphabet.

The list of sessions has an epoch and a revision of its own, which change
whenever any session changes, is added or is deleted.

A device keeps the ``epoch`` and ``rev`` of its last answer and sends them
back as ``since``:

.. code-block:: json

   {"op": "transcript", "session": "s-k3m7q2xw7d4ha5ze",
    "since": {"epoch": "ejkrymsyz", "rev": 65}, "wait_s": 15}

``since`` remains a number (Unix seconds, or the cursor of ``sync``) in
every other query and in the queries of 1.2.

Changes of a transcript
-----------------------

``{"op": "transcript", "session": ID, "since": {"epoch", "rev"}, "limit": N, "wait_s": S}``
    The entries changed or added after the revision ``rev``, and the
    numbers of the entries removed after it. ``before`` and ``after``
    cannot be combined with ``since`` (``bad_query``). The answer has:

    .. list-table::
       :widths: 16 84

       * - ``entries``
         - The entries changed or added, in their current form, ordered by
           ``seq``; each entry appears once, however often it changed.
       * - ``removed``
         - The ``seq`` of the entries removed, ascending.
       * - ``epoch``, ``rev``
         - The cursor for the next query. When ``more`` is true, ``rev`` is
           the revision of the last change included, so that the next query
           continues with the following change.
       * - ``more``
         - More changes follow: the answer reached ``limit`` changes (at
           most 100) or 256 KiB. Changes are cut in the order of their
           revisions.
       * - ``first``, ``last``
         - The smallest and largest ``seq`` among ``entries``.
       * - ``reset``
         - The cursor cannot be continued; see below.

    Without ``since`` the query answers as in 1.2, with ``epoch`` and
    ``rev`` added for a device with ``live``, so that a device reads the
    newest page once and then follows the changes.

The reset rule
--------------

The Inbox answers ``reset: true``, together with the newest page of the
transcript (as a query without ``since`` would), the current ``epoch`` and
``rev``, when:

* the cursor's epoch is not the session's epoch;
* the cursor's revision is above the session's revision (the cursor does
  not come from this Inbox, or the Inbox's data was restored);
* the cursor's revision is below the session's *floor*: removed entries are
  reported for seven days, after which their records are forgotten and the
  floor rises to the revision of the latest removal forgotten. A cursor
  older than that cannot learn of the removal;
* the owner switched masking (the routing policy's ``redact``) on or off
  since the cursor: the change alters how every entry reads, so every
  session receives a new epoch and every device fetches its copy again,
  masked by the rules now in force.

On ``reset`` a device replaces what it holds of the transcript with the
page and continues from the new cursor; it may read older pages with
``before`` as in 1.2.

Sessions and the list
---------------------

``{"op": "session", "id": ID, "since": {"epoch", "rev"}, "wait_s": S}``
    The session and its turns as in 1.2, with the session's ``epoch`` and
    ``rev``. With ``since``, the query first waits (see below) until the
    session's cursor differs from ``since``.

``{"op": "sessions", "state": S, "since": {"epoch", "rev"}, "roots": B, "wait_s": S}``
    The list as in 1.2, with the list's ``epoch`` and ``rev``, and ``rev``
    on each session. With ``since`` as a cursor, the query waits until the
    list's cursor differs from it and then answers with the list as a whole
    (``state`` and ``limit`` apply; no time filter). A device compares each
    session's ``rev`` with the one it holds to see which sessions changed.
    The list changes with every tool an agent runs (``last.tool``); a
    waiting read of the list that sees a change therefore answers two
    seconds after it, with the changes of that time, and at most once
    every five seconds per device, never later than ``wait_s``. A cursor
    that is already behind is answered at once.

.. _waiting-reads:

Waiting reads
=============

With ``wait_s`` (seconds, at most 15; larger values count as 15) and a
cursor in ``since``, the Inbox holds the query when nothing has changed
after the cursor, and answers as soon as something changes, or with no
changes when the time ends. The limit of 15 seconds keeps a waiting read
inside a phone's network timeouts and inside the anet daemon's limit of 60
seconds for a capability call. A waiting read through an upstream's query
proxy (:doc:`members`) is subject to the same limit.

A device holds at most one waiting read per query and session: one
``transcript`` and one ``session`` read of the same session hold separate
slots, so that a device may wait on both, and the list (``sessions``) is
one slot. A device holds at most four waiting reads at once over all
slots. A second waiting read in the same slot ends the first, which
answers at once without changes; a fifth waiting read is refused with
``wait_limit``.

A device's first read without ``since`` carries the cursor as it was
before the page was read: what changes meanwhile is sent again with the
next read rather than lost, so a device may receive an entry it already
holds and replaces it.

While a device waits on a transcript, the Inbox indexes the agent's file
every second, and at once whenever a hook of the agent reports activity,
so that the waiting read answers within about a second of the agent's
writing.

.. _presence:

Presence
========

``{"op": "presence", "visible": B, "focus": ID, "at": T}``
    The device reports whether the owner sees the application
    (``visible``, default true) and what it shows (``focus``: a task id or
    a session key; empty for an overview). ``at`` is the device's own time
    and is informational. The answer is ``{"ok": true, "time": T}``, the
    Inbox's time. A device reports when what it shows changes and at least
    every 60 seconds while visible.

A waiting read counts as presence: the device is visible and shows the
session it waits on (its latest turn).

Presence decides where a notice alerts, never whether the owner counts
as away for a request: that remains the owner's report at this computer
(``POST /v1/presence``) and the idle time of the agent's terminal
(:doc:`requests`). A window of ANet One on screen is presence of the
desktop, not of the owner.

A device counts as *active* when it reported within the last 180 seconds
and was visible. The Inbox keeps presence in memory only; it is forgotten
when the Inbox restarts and when the device is removed. ANet One reports
the presence of the desktop on this computer through the local interface
(:doc:`../reference/local-api`). How presence changes alerts is described
in :ref:`presence-routing`.

.. _subtasks:

Subtasks
========

A task may be a subtask of another task (``parent``), on this Inbox or,
when it was delegated (:ref:`delegation`), on another of the owner's
computers. For a receiver with ``subtasks``, the task object
(:ref:`task-object`) carries:

.. list-table::
   :widths: 16 84

   * - ``parent``
     - The id of the parent task, when it is a task of this Inbox.
   * - ``ref``
     - The global reference of the task's session: the Inbox's AID, a
       slash and the session key, at most 96 bytes. It names the same
       session wherever the device reads it from.
   * - ``parent_title``
     - The title of the parent task, at most 120 bytes. A request of a
       subtask is shown with both titles (for example, *Quarterly report ›
       Check the figures*).

A session in the answers of ``sessions`` and ``session`` carries, for such a
device, ``parent`` (the session key of the parent session), ``ref``, and
``children`` when it has subtasks:

.. code-block:: json

   {"working": 1, "waiting": 1, "done": 3, "failed": 0, "asks": ["a-aji7xgkwgiiny252"]}

``working``, ``waiting``, ``done`` and ``failed`` count the subtasks by the
state shown to the owner (a cancelled subtask counts as ``failed``; a
delegation not yet accepted as ``working``); ``asks`` are the open requests
of the subtasks. With ``"roots": true`` the query ``sessions`` lists only
sessions without a parent; the subtasks are read with ``session``.

Copies of ANet One sessions
===========================

ANet One runs its agents on the owner's computer itself. While at least one
of the owner's devices may read transcripts (the switch ``transcripts`` is
``compact`` for it, and it declared ``transcript``), ANet One publishes a
compact copy of each session to the Inbox through the local interface. The
devices read these sessions with the same queries as any other; they are
marked ``app`` ``anet-one`` and carry the project's name as ``label``.

The copy holds the entries of contract 1.2 and nothing else: texts of at
most 4,000 characters, details of at most 16 KiB, every text masked by the
Inbox's rules, and a tool's output only while a device may read tool
output. Each change ANet One publishes receives the session's next
revision, as an entry of a Claude Code transcript does. When no device may
read transcripts any longer, the Inbox deletes every copy at once and tells
ANet One to stop; a copy is deleted with its session.
