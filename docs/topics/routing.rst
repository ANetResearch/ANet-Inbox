=======
Routing
=======

The routing policy decides which of the owner's devices receive which
messages, with what priority and when. It belongs to the owner: every
behaviour below is a switch with a default, the policy is stored in the
Inbox, and it applies to every agent alike. Nothing about the owner's
devices or habits is collected to decide; the Inbox applies the switches as
they are set.

Order of evaluation
===================

For every message and every device of the group, the Inbox evaluates in
this order:

1. **The device group.** Only the owner's devices receive messages;
   registrars receive none.
2. **Switches.** The device's own switches, or else those of its class
   (card, phone, desktop); the rule for the agent's thread; the switch of
   the agent's application.
3. **Form and size.** The message is shaped for the device
   (:ref:`shaping`). A request that no device can answer before it expires
   is refused with ``no_surface``.
4. **Quiet hours.** During the quiet hours of a device class, messages are
   delivered silently and requests are held until the hours end.
5. **Rate.** Progress of a task is coalesced, and a card receives a limited
   number of messages an hour.
6. **Masking and queueing.** Secrets are masked (:ref:`redaction`) and the
   copy is queued for the device (:doc:`delivery`).

Classes of messages
===================

.. list-table::
   :header-rows: 1
   :widths: 20 80

   * - Class
     - Messages
   * - ``decisions``
     - Requests: approvals, confirmations, plan approvals, choices and
       questions.
   * - ``lifecycle``
     - A task started, waits for a request, resumes, finished, failed or was
       cancelled.
   * - ``progress``
     - Steps and milestones of a task.
   * - ``conversation``
     - The agents' texts to the owner, and the owner's texts to a task
       copied to the owner's other devices.

Notices without a task follow their own priority and are not switched by
class.

Switches by device class
========================

.. list-table::
   :header-rows: 1
   :widths: 28 18 18 18

   * - Key ``classes.<class>``
     - ``card``
     - ``phone``
     - ``desktop``
   * - ``decisions``
     - on
     - on
     - on
   * - ``lifecycle``
     - on
     - on
     - on
   * - ``progress``
     - off
     - on
     - on
   * - ``conversation``
     - on
     - on
     - on

``devices.<AID>`` overrides any of the four switches for one device; a
switch it leaves out follows the class.

Within these switches the Inbox applies fixed rules that keep a card quiet:

* a card is told that a task started only when that card submitted it;
* *waiting* and *resumed* reach desktops only; phones and cards learn of a
  waiting task from the request itself;
* a finished task alerts a card that submitted it, or when the task ran at
  least ``long_task_s`` seconds (default 120); otherwise the result is
  silent;
* a failed task is urgent, a cancelled one silent;
* the result of a turn of an interactive session does not alert phones
  while the owner is at the session's terminal (``away_after_s``); it
  reaches them silently;
* the owner's own texts are never copied to cards, and reach only devices
  with the feature ``task``.

Agent rules
===========

``agents`` is a list of rules, the first whose ``thread`` matches applies
(``*`` matches any characters: ``claude:*``). A field a rule leaves out
takes its default.

.. list-table::
   :header-rows: 1
   :widths: 18 22 60

   * - Field
     - Default
     - Meaning
   * - ``routing``
     - ``true``
     - ``false``: nothing of these agents reaches a device; their requests
       are refused with ``no_surface``.
   * - ``approvals``
     - ``always``
     - Approvals, confirmations and choices: ``always``, ``away`` (only
       while the owner is away from this computer) or ``never``.
   * - ``questions``
     - ``away``
     - Questions, multi-selects and plan approvals: ``always``, ``away`` or
       ``never``.
   * - ``progress``
     - ``milestones``
     - ``milestones``, ``all`` (steps too) or ``off``.
   * - ``card_titles``
     - ``true``
     - ``false``: cards show the agent's name instead of task titles.

A request routed only while the owner is away is refused with
``owner_present`` when the owner is at this computer:

* the agent reports the owner present (``present`` in the request), or a
  desktop application reported presence that is still in force (``POST
  /v1/presence``, for ``ttl_s`` seconds, default 60);
* or the request carries the idle time of the session's terminal
  (``idle_s``, which the Claude Code hooks report) and it is below
  ``away_after_s`` (default 120 seconds; ``0`` ignores the terminal).

Headless sessions, and sessions whose terminal cannot be read, count as
away. Presence is kept in memory only and never sent.

``apps.<application>`` (``claude-code``, ``anet-one``, ``mcp``, ``cli``,
``scheduler``) switches an application's agents off as a whole; absent
means on.

Quiet hours
===========

``quiet.<class>`` sets the quiet hours of a device class: ``on``, ``from``
and ``to`` (``HH:MM`` in this computer's time zone; the hours may cross
midnight) and ``asks``:

``hold`` (default)
    A request is held and delivered when the quiet hours end, if it is
    still open. A device whose hold ends after the request expires does not
    count as able to answer it.

``quiet``
    A request is delivered at once, marked ``quiet`` so that the device
    shows it without an alert. A card whose firmware does not declare the
    feature ``quiet`` (firmware earlier than 0.6.0) would alert; it
    receives the request when the quiet hours end, as with ``hold``.

``deliver``
    A request is delivered as at any other time.

Other messages are delivered at once without an alert. By default the
quiet hours of cards are 22:00 to 07:30; phones and desktops have none.

Rate
====

``progress_every_s.<class>``
    The least time between two progress messages of one task to one device
    (card 600 s, phone 60 s, desktop 10 s). A newer progress message
    replaces one that still waits, so a device receives the current state
    rather than a backlog; the result of a task withdraws its waiting
    progress.

``card_budget``
    Per card and hour, at most ``alerting`` messages with an alert (default
    6) and ``silent`` messages in all (default 30). Requests and closes
    never count and are never held back. Messages beyond the budget lose
    their alert or are not sent, and when the hour ends the card receives
    one notice that counts them, such as *5 updates from Claude Code*.

Provisional tasks
=================

A turn of an interactive session (:doc:`tasks`) is provisional: it reaches
the devices only when it has run ``visible_after_s`` seconds (default 120),
asks a request, reports a milestone or says something. Short exchanges at
the computer stay there. A milestone of a turn comes from the agent's own
plan (:doc:`claude-code`).

Other switches
==============

.. list-table::
   :header-rows: 1
   :widths: 26 14 60

   * - Key
     - Default
     - Meaning
   * - ``redact``
     - ``true``
     - Mask secrets in what agents send (:ref:`redaction`).
   * - ``followups``
     - ``true``
     - A message to an ended task starts a follow-up task; ``false``
       refuses it with ``task_ended``.
   * - ``visible_after_s``
     - 120
     - Seconds after which a provisional turn is shown (0–86400).
   * - ``long_task_s``
     - 120
     - Seconds after which a finished task alerts a card (0–86400).
   * - ``away_after_s``
     - 120
     - Seconds without input at a session's terminal after which the owner
       counts as away (0–86400); ``0`` ignores the terminal.
   * - ``phone_wake``
     - ``true``
     - Wake phones that fetch their messages when a request or an
       alerting message waits for them (:ref:`phone-wake`).
   * - ``phone_wake_every_s``
     - 120
     - The least seconds between two wakes of one phone (30–3600).
   * - ``phone_ring``
     - ``true``
     - Ring phones that declared the feature ``ring`` through their push
       relay (:ref:`phone-ring`). Off, no phone is rung and the phones'
       reports read ``off``.
   * - ``ring_hosts``
     - ``[]``
     - The host names a phone's ring URL may name, at most 16, lower-case
       DNS names without port. Empty: the host of the hub the node uses,
       read again every ten minutes (after 30 s while the node does not
       report it).
   * - ``retention.content_days``
     - 30
     - Days the Inbox keeps messages, decided requests and ended tasks; 0
       keeps them.
   * - ``retention.audit_days``
     - 90
     - Days it keeps the audit trail and ended grants; 0 keeps them.

.. _session-switches:

Sessions, prompts, transcripts and resumption
=============================================

Five switches decide what the owner's devices of contract 1.2 may see of
the agents' sessions and do with them (:ref:`sessions`). Each is set for
the Inbox, for a class (``classes.<class>.<key>``) or for one device
(``devices.<AID>.<key>``); a device's setting wins over its class, a
class's over the Inbox's, and ``null`` restores the default.

.. list-table::
   :header-rows: 1
   :widths: 26 14 60

   * - Key
     - Default
     - Meaning
   * - ``sessions``
     - ``true``
     - Devices with the feature ``session`` may list sessions and their
       turns (queries ``sessions`` and ``session``); off, they are refused
       with ``sessions_off``.
   * - ``prompts``
     - ``true``
     - The masked prompt of a turn (at most 1000 bytes) travels in the
       task object and in the session queries. Cards never receive it.
   * - ``transcripts``
     - ``off``
     - ``compact``: the queries ``transcript`` and ``entry`` are answered
       (compact entries read from the agent's own transcript at request
       time); ``off``: refused with ``transcript_off``. Cards never
       receive transcripts.
   * - ``transcripts_tool_output``
     - ``false``
     - The query ``entry`` includes a tool call's output (masked, at most
       16 KiB). Only while ``transcripts`` is ``compact``.
   * - ``resume``
     - ``false``
     - A ``text`` with ``resume`` starts a run of the agent without a
       terminal that continues an ended session (:ref:`resume`); off, it
       is refused with ``resume_off``. Never for cards.

To read the transcripts of one Inbox on the owner's phones and desktops,
and to resume its sessions from them:

.. code-block:: sh

   anet-inbox policy set transcripts compact
   anet-inbox policy set resume true
   anet-inbox policy                       # the switches for each device

``--class phone`` or ``--device NAME`` limits a setting to a class or one
device. The owner's application on the Inbox's own computer (the local
interface) follows the class ``desktop``.

A transcript is the agent's own record of the session, read from its file
when a device asks for it, masked on the way out; the Inbox keeps only an
index of where each entry is. A transcript holds the owner's conversation
with the agent, including what tools read and printed: turn ``transcripts``
on only for the Inboxes whose conversations the owner wants on their
devices, and ``transcripts_tool_output`` only where tool output may leave
the computer.

The copies of ANet One sessions (:doc:`sessions`) follow the same
switches: ANet One publishes them only while at least one device may read
transcripts, includes a tool's output only while at least one such device
may read tool output, and the Inbox deletes every copy as soon as a change
of the policy, or the removal of a device, leaves no device that may read
transcripts.

.. _presence-routing:

Presence (1.3)
==============

Devices of contract 1.3 with the feature ``presence`` report what the
owner is looking at (:ref:`presence`); ANet One reports the same for the
desktop. A device is *active* while it reported within the last 180
seconds and was visible; a phone the Inbox rings (:ref:`phone-ring`) is
active for 75 seconds after its report, so that a phone put away is not
taken for a phone in use. A report ``visible`` false ends the device's
waiting reads at once, and a waiting read that ends after it does not make
the device visible again. For a notice, a text or a result about a task,
after the switches above have decided which devices receive it and how:

1. When an active device shows the task (its ``focus`` is the task, its
   session, its parent task or the parent's session), every device
   receives the message without an alert, as the owner already sees it.
2. Otherwise, when any device is active, the most recently active one
   alerts as the policy decides and the others receive the message without
   an alert. When that device is the desktop of this computer, the owner's
   phones do not alert.
3. Otherwise, when no device is active, the policy decides as before,
   including the wake of phones that fetch (:ref:`phone-wake`).

Requests are not affected: the rules for requests, and for an owner away
from the terminal (:doc:`requests`), stay as they are; in particular, a
window of ANet One on screen does not make the owner count as present. Progress is not
affected either. Presence lowers alerts only; it never raises a priority
and never adds a device.

.. _phone-wake:

Waking phones
=============

A phone of contract 1.1 that declared ``pull`` fetches its messages
(:doc:`delivery`). While ``phone_wake`` is on, the Inbox sends such a phone
the content-free wake of :ref:`wake` when a request, or a message with an
alert (priority 1 or 2), is queued for it:

* The first such message wakes the phone at once. Further ones within
  ``phone_wake_every_s`` of that wake lead to one more wake when the
  interval ends, and only if the phone has not fetched by then: a burst of
  messages costs at most two wakes.
* A message without an alert wakes nothing: priority 0, any message other
  than a request during the phone's quiet hours, and a request delivered
  quietly (``asks`` ``quiet``).
* During the phone's quiet hours, a request held until they end wakes the
  phone when they end, if it is still waiting; with ``asks`` ``deliver`` a
  request wakes it at once. A wake left for the end of an interval that
  falls in quiet hours is dropped unless it is for such a request.
* Turning ``phone_wake`` off stops every wake, including those already
  left for later. Removing a phone from the group drops its wakes.

Cards, desktops, phones that receive calls and devices of contract 1.0
are never woken. A failed wake is not repeated; the phone still fetches on
its own schedule.

For a phone the Inbox rings, a ring replaces the wake of each copy it
announces, and the wake is sent after all when the ring ends without the
relay accepting it (:ref:`phone-ring`).

.. _phone-ring:

Ringing phones
==============

A phone that declared the feature ``ring`` (ANet Inbox 0.4.1, :ref:`ring`)
is *armed* while ``phone_ring`` is on, its declaration is valid and names
one of the ring hosts, and its relay has not reported it unknown (until
the phone declares again) or without rings (then it is tried again an
hour later). A declaration whose host is no longer among the ring hosts
(``ring_hosts`` changed, or the node reports another hub) is not rung
and reads ``none`` in the phone's report, so that the phone declares
again. The Inbox rings an
armed phone, that is, posts one sealed alert through its relay, for these
events only; the copies and their priorities are those of every other
device:

* **A task finished or failed** (a task without a parent): when the copy
  routed to the phone alerts. A result while the owner types at the
  session's terminal (within ``away_after_s``) is silent and does not ring;
  quiet hours and presence (above) silence it in the same way. A
  cancelled task never rings.
* **A request**: when the owner is away from the session's terminal, at
  once. When the owner is present, the request reaches the devices as
  before, and the Inbox checks each minute while it waits, first when
  ``away_after_s`` has passed since the last input: once the owner counts
  as away, the phone rings. A headless run counts as away. During quiet
  hours with ``asks`` ``hold`` the ring waits for their end, and goes then
  if the owner is away; with ``quiet`` there is no ring, with ``deliver``
  it goes at once.
* **The agent needs the owner at the computer** (a permission prompt at
  the terminal, an idle prompt): when the owner is away, outside quiet
  hours, at most once per task (or thread) in ten minutes, and not while a
  request of the task that rang still waits. Presence (above) applies as
  to every notice: nothing rings while a device shows the task, and only
  the device active most recently may ring.
* **The close of a request that rang**, to every phone it rang except the
  one that answered, so that the banner is replaced.

Texts, other notices, status, progress and the results of subtasks never
ring. A phone receives at most 20 rings in ten minutes (closes not
counted); an event beyond that keeps its wake. A result or an attention
ring is tried for 15 minutes, a request ring until the request expires
(at most four hours), a close for 15 minutes; the rings of one phone go in
order, and they survive a restart of the Inbox.

.. _redaction:

Masking secrets
===============

While ``redact`` is on, the Inbox masks secrets in requests, notices, the
agents' texts, progress steps, task titles and results before it stores or
sends them: access tokens with a known prefix (the prefix stays, so that the
owner sees what kind of token it was), cloud keys, JSON web tokens, private
keys, bearer and basic credentials, passwords in URLs, and values of
settings named like secrets. When a request is about writing a file that
holds credentials, what is written and the preview of the change are
withheld; the file name stays. The owner's own texts are left as written.
Masking runs on this computer; it is a safeguard against common shapes,
not a guarantee.

Changing the policy
===================

.. code-block:: sh

   anet-inbox routing                              # the policy in force
   anet-inbox routing set classes.card.progress=true quiet.card.from=23:00
   anet-inbox routing set 'agents=[{"thread":"claude:*","questions":"always"},{"thread":"*"}]'
   anet-inbox routing reset                        # the defaults
   anet-inbox policy set transcripts compact --class desktop

The local interface offers the same: ``GET /v1/routing`` and ``POST
/v1/routing`` with a JSON merge patch (objects merge, ``null`` restores a
default), and ``POST /v1/routing/reset``. A change is checked before it
applies and is recorded in the audit trail; a refused change leaves the
policy as it was.
