===========
Claude Code
===========

The Inbox routes Claude Code's permission requests to the owner's devices
and reports the end of long turns.

Installing the hooks
====================

.. code-block:: sh

   anet-inbox hooks install claude

The command adds four hooks to ``~/.claude/settings.json`` (``--settings``
selects another file, for example a project's ``.claude/settings.json``),
keeps a copy of the previous file, and asks for confirmation:

``PermissionRequest``
    Every permission request becomes a request to the devices. The hook
    waits for the outcome.

``UserPromptSubmit``
    Records the start of a turn.

``Stop``
    Sends a notice when a turn ran longer than two minutes.

``Notification``
    Sends a notice when Claude Code waits for input (priority 1) or needs an
    answer (priority 2).

``anet-inbox hooks uninstall claude`` removes exactly these entries.

Outcomes
========

.. list-table::
   :header-rows: 1
   :widths: 30 70

   * - Outcome on the device
     - Decision in Claude Code
   * - Allowed
     - The tool runs.
   * - Denied
     - The tool does not run; Claude receives the reason.
   * - Expired, or no device can answer
     - Interactive session: no decision, so Claude Code shows its own
       prompt in the terminal. Headless session: denied.
   * - The Inbox is not running
     - As for an expired request.

The hook classifies each tool call before it asks: read-only commands are
low risk; file changes and most commands are medium risk; commands that
delete, overwrite history, send data out of the machine, change permissions
or touch credentials are high risk and can be approved on a phone or
computer only. The request's details hold the tool input and the working
directory.

Headless runs
=============

Set ``ANET_INBOX_HEADLESS=1`` for runs without a person at the terminal,
such as ``claude -p`` in a scheduled job. Requests then live 30 minutes, and
a request that expires is a denial.

Environment
===========

``ANET_INBOX_HEADLESS``
    ``1`` for a headless run.

``ANET_INBOX_THREAD``
    The thread of the session's messages. Default ``claude:<directory>``.

``ANET_INBOX_AGENT``
    The agent name shown on devices. Default ``Claude Code``.

``ANET_INBOX_LONG_TURN_S``
    The turn length, in seconds, above which ``Stop`` sends a notice.
    Default 120.
