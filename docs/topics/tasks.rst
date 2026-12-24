=====
Tasks
=====

A task is a piece of work of an agent that the owner can follow and
steer. It starts in one of two ways:

* **from a device**: an instruction from an owner device to the agents of
  an Inbox, a ``task`` message from ANetHi, or a ``text`` or ``voice``
  message that a device sends to the Inbox;
* **from an agent**: an agent that works on its own (an interactive Claude
  Code session, an ANet One session, a script) declares the task itself
  (:ref:`agent-tasks`).

Both kinds are routed by the owner's policy (:doc:`routing`) and carry
the task object of contract 1.1 to the devices that read it.

Life of a task
==============

1. A device sends the instruction. The Inbox stores the task as *open* and
   acknowledges it. The audio of a voice instruction is kept in
   ``files/<id>.ul``.
2. An agent takes the next task (``anet-inbox tasks next``, the MCP tool
   ``next_task`` or ``GET /v1/tasks/next``). The task becomes *claimed*; no
   other agent receives it.
3. Text, voice and quick messages that arrive in the thread of a claimed
   task are kept as its input instead of starting a new task. The agent
   reads them with ``tasks input``.
4. The agent may report progress (``tasks progress``). Devices that declared
   ``status`` show it; a progress report of contract 1.0 counts as a
   milestone.
5. The agent finishes the task with a result (``tasks finish``). The Inbox
   sends it to the devices as ``result``, or as a notice that starts with the
   outcome to devices without ``result``.

A device cancels a task with a ``task`` message whose ``task.op`` is
``cancel`` and whose ``reply_to`` names it. The task's open requests are
withdrawn, its agent learns of the cancellation from its inbound messages,
and the devices receive the result *cancelled*.

.. _agent-tasks:

Agent tasks
===========

An agent declares a task with ``POST /v1/agent/tasks`` (``thread``,
``agent``, ``app``, ``title``, ``source``, ``source_ref``,
``provisional``). One task stays open per ``source_ref`` (a session); the
Inbox stores only a hash of it. The agent then reports:

``POST /v1/agent/tasks/{id}/status``
    A lifecycle event or progress: ``ev`` (``started``, ``step``,
    ``milestone``, ``waiting``, ``resumed``), ``step``, ``n``, ``of``,
    ``pct``. A request that names the task marks it *waiting*, and its
    answer *resumed*, without a report of the agent.

``POST /v1/agent/tasks/{id}/say``
    A text to the owner.

``POST /v1/agent/tasks/{id}/finish``
    The result: ``state`` (``done``, ``failed``, ``cancelled``) and
    ``text``. Progress that still waits for a device is withdrawn, and the
    task's grants end.

``GET /v1/agent/tasks/{id}/inbound?wait=S``
    The owner's texts to the task not yet taken, and whether the task has
    ended (cancelled by the owner). Each text is given once.

Turns
=====

An agent's hooks report the turns of an interactive session with ``POST
/v1/turns``, naming the session in ``source_ref``:

``start``
    The owner submitted a prompt. Its first line that is not markup is the
    title. Each turn is a provisional task: it reaches the devices only
    when it runs long enough, asks, reports a milestone or speaks
    (:doc:`routing`). A short exchange at the computer does not alert the
    devices; the session queries of contract 1.2 still list it
    (:ref:`sessions`). The turn gets its number in the session, its origin
    and the masked prompt (``title`` carries the prompt, ``prompt_id`` the
    agent's id of it).

``stop``, ``fail``
    The agent has answered, or the model service failed; ``text`` is the
    result.

``interrupt``, ``idle``
    The turn was interrupted; ``idle`` (the session waits for a prompt)
    ends only a turn that was not yet shown. The turn's open requests are
    withdrawn.

``end``
    The session ended: an open turn is cancelled, and messages to its
    turns are no longer held.

``deliver``
    Takes the owner's messages to the session's turns. ``start`` and
    ``stop`` take them too with ``deliver``; a ``stop`` that takes any
    leaves the turn open, since the agent goes on with them. ``activity``
    (``Name: label``) records the tool the agent ran last.

``plan``
    The agent's own plan changed (``plan.items``: ``id``, ``subject``,
    ``status`` ``pending``, ``in_progress``, ``completed`` or
    ``deleted``; ``plan.replace`` for a whole list). When the item in
    progress changes, the task reports a milestone with the item's subject
    and its place, ``n`` of ``of``; a milestone shows the task.

``attention``
    The agent needs the owner at the computer: a task already shown is
    marked *waiting*; otherwise an urgent notice is sent while the owner is
    away.

Every event may carry ``transcript`` (the agent's transcript file) and
``cwd`` (the session's working directory); the Inbox records the session
under its key (:ref:`task-object`).

A request that names the session (``source_ref``) belongs to the session's
open turn. A run bound to a task (``task_id``, the scheduler's runs) keeps
that task: only ``deliver``, ``plan`` and ``attention`` apply to it.

The owner's texts
=================

A text, voice or quick message from a device whose ``reply_to`` names a
task, or a message about a task, is input for that task's agent. A text
written at this computer reaches a task with ``POST
/v1/tasks/{id}/message``. While the task is open, the text is kept as
input (acknowledged ``input``) and copied, without ``agent``, to the
owner's other devices that read tasks. When the task is an ended turn of a
session that has not ended, the text is held for the session's next turn
(acknowledged ``input``); the owner may start held texts as a new task
instead (``POST /v1/tasks/{id}/followup``). When any other task has ended,
the text starts a follow-up task whose task object names the ended one in
``after``; with the switch ``followups`` off it is refused with
``task_ended``.

The owner lists tasks with ``anet-inbox tasks``, ``GET /v1/tasks`` or the
query ``tasks``, and reads one with ``GET /v1/tasks/{id}`` or the query
``task``.

Threads
=======

Every message belongs to a thread. An agent that only takes tasks of its own
thread passes ``--thread`` (``thread`` in the MCP tool); the Claude Code hooks
use ``claude:<directory>``.

.. _start-task:

Starting work in a project (1.3)
================================

A device of 1.3 with the feature ``start`` starts a task in a project of
this computer with a ``task`` message whose ``task.op`` is ``new``:

.. code-block:: json

   {"id": "t-n13", "kind": "task", "at": 1796800000,
    "text": "Fix the broken link on the home page",
    "task": {"op": "new", "project": "p-web", "role": "writer"}}

``text`` is the instruction. ``project`` is the key of a project from the
query ``projects``; without it the task runs in the folder *ANet Tasks*.
``role`` is the key of an agent role from the same query. ``title`` is
optional; the task's title is the text's first line without it. The device
first reads what it may offer:

``{"op": "projects"}``
    ``projects``: the projects opened in ANet One on this computer within
    the last 30 days, and the folder *ANet Tasks* (``tasks``: true, listed
    first), the others by the time they were last opened, newest first; each
    with ``id``, ``name`` and ``opened``. ``roles``: the agent roles
    (``id``, ``name``). ``app``: ``anet-one`` when ANet One takes new tasks
    on this computer, else empty, in which case the lists are empty and a
    new task goes to the Inbox's other agents. A project's path never
    leaves the computer. Cards and registrars are refused with
    ``not_owner``.

The Inbox refuses (acknowledgement ``task`` ``refused``) a project it does
not list with ``unknown_project``, a role it does not list with
``unknown_role``, and a card, a registrar or another person's Inbox with
``not_owner``; another folder is added on the computer itself, in ANet
One. Otherwise the acknowledgement has ``task`` ``accepted`` and
``task_id``, the message's id. When ANet One is registered on this computer
(:doc:`../reference/local-api`) it takes the task and reports which
session works on it, so that the device follows the task as that session's
turn; otherwise the task waits for the Inbox's agents as any task from a
device does (``tasks next``, the scheduler, an MCP client). When ANet One
unregisters, the tasks it has not taken go to the other agents.

.. _run-on:

Starting work on another of the owner's computers (1.3)
-------------------------------------------------------

The owner's application on this computer starts work on another of the
owner's computers (*Run on*) with the same two calls a device makes, sent
by this Inbox: the query ``projects`` and a ``task`` message with
``task.op`` ``new``. The other computer's Inbox answers from its own
registration of ANet One and decides as for any desktop of its group, so
its refusals (``unknown_project``, ``unknown_role``, ``not_owner``) reach
the application unchanged. The local interface has two endpoints for this,
``POST /v1/computers/projects`` and ``POST /v1/computers/tasks``
(:ref:`local-computers`).

* Only a computer whose Inbox this one joined (``via`` ``upstream`` in
  ``GET /v1/computers``) is reached this way. A computer that joined this
  Inbox is refused with ``not_supported``, and a collaborator's computer
  with ``not_owner``. Two computers may each join the other's Inbox; each
  then reaches the other. Each is then both an upstream and a desktop of
  the other, and what only a device sends (a task started there, its
  cancellation, an answer to a request) is taken from the desktop.
* A computer is named by its AID or by its name. The owner's computers
  are matched first; a name that two of them have is refused with
  ``ambiguous_computer``.
* Whether the other computer starts work in projects is read from its
  answer to ``hello``: contract 1.3 and the feature ``start``. An older
  Inbox is refused with ``not_supported`` before anything is sent, so that
  the application can use the task of a thread instead (``POST
  /v1/upstreams/{aid}/tasks``). The answer is kept for an hour, and for ten
  minutes while the computer does not start work in projects; joining and
  ``POST /v1/upstreams/{aid}/hello`` renew it.
* The task is sent at once and the answer waits up to 20 seconds. When the
  other computer does not answer in time, the message goes through the
  delivery queue under the same id, which the other computer accepts only
  once; its later answer is recorded in the mirror. The application may
  give the id itself and repeat a request whose answer it did not get;
  nothing is sent twice. A request that ends before the task is sent
  sends nothing.
* A refusal that cannot change when repeated (the computer's code, or a
  permanent refusal by its node) is reported as ``refused`` with that
  code, never as ``queued``. A computer that refuses ``task.op`` ``new``
  as unknown (``bad_task``, an older Inbox) is asked with ``hello`` again
  before the next start.
* The task appears in the mirror at once (state ``queued``) with its title,
  and follows the other computer's reports from then on. A refusal ends it
  as ``failed``; its result is a sentence in the Inbox's language ("The
  project is not available on Server."), not the code.
* Run on is the owner's own action. Agents do not start tasks this way;
  they delegate (:ref:`delegation`), which keeps the switch *accept work
  from agents on* and the rule of one hop.

.. _delegation:

Delegation between the owner's computers (1.3)
==============================================

An agent on one of the owner's computers may hand a part of its work to
the agents of another computer of the owner's: a computer whose Inbox this
one joined as a desktop (:doc:`members`), or a desktop of this Inbox's
own group. The delegating application (ANet One) asks its Inbox with
``POST /v1/delegations``; the Inbox sends the other computer's Inbox a
``task`` message whose ``task.op`` is ``delegate``:

.. code-block:: json

   {"id": "d-0001", "kind": "task", "at": 1796800000, "thread": "anet-one",
    "text": "Check the figures",
    "task": {"op": "delegate", "title": "Check the figures",
             "brief": "Compare the figures with last quarter.",
             "project": "p-fin", "role": "analyst", "notify": true,
             "parent": "t-parent",
             "ref": "bafyrei…/s-k3m7q2xw7d4ha5ze",
             "parent_title": "Quarterly report"}}

``brief`` is the hand-over: what the other agent needs to know, masked, at
most 12 KiB (the message as a whole stays within the 16 KiB of
``message.send/1``). ``project`` and ``role`` are keys of the receiving
computer's query ``projects``. ``notify`` says whether the delegating agent
wants to be woken by the result. ``parent``, ``ref`` and ``parent_title``
name the delegating task and its session.

The receiving Inbox accepts the subtask only when all of these hold;
otherwise the acknowledgement has ``task`` ``refused`` with the reason:

* the sender is one of the owner's computers (an upstream that is not a
  collaborator, or a desktop of the group): else ``not_owner``;
* the owner turned on the switch *accept work from agents on* the sending
  computer on the receiving one (off by default; ``anet-inbox computers
  accept NAME on``, or ``POST /v1/computers/accept``): else
  ``delegation_off``;
* fewer than eight subtasks from that computer are open: else
  ``too_many``;
* the project and role are listed: else ``unknown_project`` or
  ``unknown_role``;
* the delegation names the delegating task (``parent``) or session
  (``ref``), on which the sender checked the rule of one hop below: else
  ``one_hop``.

An accepted subtask is a task of the receiving Inbox with the sending
computer's name as its origin. It counts as work without the owner present:
its requests follow the receiving Inbox's rules for an absent owner and
reach the owner's devices with both titles. The receiving Inbox routes it
to ANet One when ANet One is registered there, else to its agents. A
subtask received this way does not delegate again: a second hop is refused
with ``one_hop`` on the computer that would send it. The delegating
application therefore names the delegating task or session; a delegation
that names neither, or a session the Inbox does not know, is refused with
``bad_session`` before it is sent.

The delegating Inbox keeps the message, with the brief, only while the
delegation waits to be accepted, so that it can send it again; once the
other computer accepts or refuses it, or the delegation is cancelled or
ends as unstarted, the message is deleted and only the brief's hash
remains. The switch *accept work from agents on* a computer is turned off
when that computer is removed (its device, or the upstream), so that a
computer paired again starts with the default.

An Inbox declares its contract and features to each upstream it is a
member of when it joins, and again when it starts or once an hour after
an upgrade changed them, so that the upstream learns that it takes
subtasks without a manual ``anet-inbox upstreams hello``.

The receiving Inbox sends the subtask's progress (``status``, at most one
every ten seconds) and its outcome (``result``) to the delegating Inbox,
with ``reply_to`` naming the delegation's id. A ``task`` message with
``task.op`` ``cancel`` and ``reply_to`` the delegation's id cancels it.

On the delegating computer a delegation has the state ``sent`` until the
other computer acknowledges it, then ``accepted``, and finally ``done``,
``failed``, ``cancelled`` or ``refused`` (with ``reason``). When the other
computer cannot be reached, the delivery queue tries again as for any
message (:doc:`delivery`) and then once an hour; a delegation still not
accepted after 24 hours ends as ``unstarted`` with
the reason ``unreachable``, and the delegating agent is told that the
subtask could not be started. The delegating session counts its
delegations among its children (:ref:`subtasks`).
