=========
Scheduler
=========

The scheduler lets the owner's devices start work without an agent session
waiting for it. When a task arrives, the Inbox starts an agent for it in a
fixed directory, and the agent's permission requests, progress and result
travel to the devices as for any other agent.

Configuration
=============

The scheduler is off by default. It is configured in the ``scheduler``
object of ``config.json`` and read when ``anet-inbox serve`` starts:

.. code-block:: json

   {"scheduler": {"enabled": true, "agent": "claude",
                  "dir": "/home/me/work", "model": "haiku", "minutes": 30}}

``enabled``
    Starts the scheduler with the server.

``agent``
    ``claude`` (default) runs Claude Code; ``command`` runs ``command``.

``name``
    The agent's name on the devices (default ``Claude Code``).

``dir``
    The working directory of every run. Required.

``path``, ``model``, ``args``
    For ``claude``: the program (default ``claude`` on ``PATH``), the model,
    and further arguments.

``command``
    For ``command``: the program and its arguments. The task text is written
    to its standard input; its standard output is the result.

``thread``
    Takes only the tasks of this thread (default: every thread).

``minutes``
    The time limit of one run (default 30).

One run at a time
=================

The scheduler takes one task, runs it to the end and then takes the next.
For Claude Code it runs::

   claude -p --output-format stream-json --verbose --permission-mode default

with the task text on standard input, so that the text never appears in a
process list. Each tool call of the agent is reported to the devices as
progress, at most once every ten seconds, until the agent writes a plan of
its own (``TaskCreate``, ``TaskUpdate`` or ``TodoWrite``); from then on the
plan's items are the task's milestones. The run's final message is the
task's result.

Permission requests
===================

The run inherits no Claude Code environment of the server. The scheduler
sets ``ANET_INBOX_TASK`` and ``ANET_INBOX_HEADLESS=1``: the ``PermissionRequest``
hook (:doc:`claude-code`) then ties each request to the task and waits up to
``headless_ttl_s`` for an answer, and the other hooks of the Inbox, when
installed, report to the same task. When the user's and the project's
Claude Code settings lack the permission hook or the plan hook, the
scheduler passes a settings file with the missing ones
(``run/scheduler-claude-settings.json``), so that nothing is asked or
reported twice.

Ending a run
============

Each run has its own process group. The scheduler ends the group, first with
``SIGTERM`` and after five seconds with ``SIGKILL``, when the task is
cancelled from a device, when the time limit passes, or when the server
stops. It never signals other processes.
