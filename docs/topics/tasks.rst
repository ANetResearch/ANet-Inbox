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

An agent hook reports the turns of an interactive session with ``POST
/v1/turns``: ``start`` when the owner submits a prompt (its first line is
the title), ``stop`` when the agent has answered, ``fail``, ``interrupt``,
and ``end`` when the session ends. Each turn is a provisional task: it
reaches the devices only when it runs long enough, asks, reports a
milestone or speaks (:doc:`routing`). A short exchange at the computer
leaves no trace on the devices.

The owner's texts
=================

A text, voice or quick message from a device whose ``reply_to`` names a
task, or a message about a task, is input for that task's agent. A text
written at this computer reaches a task with ``POST
/v1/tasks/{id}/message``. While the task is open, the text is kept as
input (acknowledged ``input``) and copied, without ``agent``, to the
owner's other devices that read tasks. When the task has ended, the text
starts a follow-up task whose task object names the ended one in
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
