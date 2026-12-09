=====
Tasks
=====

A task is an instruction from an owner device to the agents of an Inbox:
a ``task`` message from ANetHi, or a ``text`` or ``voice`` message that a
device sends to the Inbox.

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
   ``status`` show it.
5. The agent finishes the task with a result (``tasks finish``). The Inbox
   sends it to the devices as ``result``, or as a notice that starts with the
   outcome to devices without ``result``.

A device cancels a task with a ``task`` message whose ``task.op`` is
``cancel`` and whose ``reply_to`` names it.

Threads
=======

Every message belongs to a thread. An agent that only takes tasks of its own
thread passes ``--thread`` (``thread`` in the MCP tool); the Claude Code hooks
use ``claude:<directory>``.
