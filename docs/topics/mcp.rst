==========
MCP server
==========

``anet-inbox mcp`` serves the Inbox to any MCP client over standard input
and output. Each tool call is one request to the running Inbox.

Adding the server
=================

For Claude Code:

.. code-block:: sh

   anet-inbox mcp install claude

The command prints what it changes and asks for confirmation (``--yes``
does not ask; ``--dry-run`` and ``--json`` as for the hooks,
:doc:`claude-code`). With the default ``--scope user`` it registers the
server for every project through Claude Code's own command, after a copy
of Claude Code's configuration file (``~/.claude.json``, or
``$CLAUDE_CONFIG_DIR/.claude.json``) is kept next to it:

.. code-block:: sh

   claude mcp remove --scope user anet-inbox    # only when already registered
   claude mcp add --scope user anet-inbox -- /path/to/anet-inbox mcp

A non-default Inbox directory is passed with ``-e ANET_INBOX_DIR=...``.
``--claude`` names the ``claude`` program when it is not on ``PATH``.
``--scope project`` writes the entry into a project's MCP configuration
file instead (``--file``, default ``./.mcp.json``), with a backup when the
file exists; other servers in the file are kept.
``anet-inbox mcp uninstall claude`` removes the registration in the same
way. ``anet-inbox hooks status claude`` reports it.

Other clients take the same command, ``anet-inbox mcp``, as a stdio server.

The session
===========

The server follows the session it serves. Its thread is
``ANET_INBOX_THREAD``, else ``claude:<directory>`` when the client is Claude
Code (the thread of the hooks) and ``mcp:<directory>`` otherwise. A run
bound to a task (``ANET_INBOX_TASK``, set by the scheduler) works on that
task. A tool that concerns a task takes ``task_id``; without it, the bound
task; without that, the task the agent of the thread works on: the turn
the hooks opened, or a task declared with ``start_task``. Explicit calls
therefore attach to the turn the owner already follows, instead of
starting a second task.

Tools
=====

``notify``
    Sends a notice: ``text``, optional ``title`` and ``priority`` (0, 1 or
    2). A card shows about 190 bytes.

``say``
    A message to the owner about the current task (``text``, ``task_id``,
    ``priority``); without a task, a plain message. The owner's reply
    reaches the agent at its next tool call when the hooks of the
    ``messages`` profile are installed, and through ``messages`` in any
    case.

``ask``
    Asks the owner and waits for the outcome: ``question``, ``form``,
    ``risk``, ``category``, ``options``, ``ttl_s``, ``detail``,
    ``task_id``.

    .. list-table::
       :header-rows: 1
       :widths: 16 84

       * - ``form``
         - Meaning
       * - ``approval``
         - The default: allowed, denied or expired, which the agent must
           treat as denied.
       * - ``confirm``
         - An approval that confirms an action (*Confirm*, *Cancel*).
       * - ``choice``
         - One of ``options`` (the default when options are given).
       * - ``question``
         - ``options`` as suggestions, or the owner's own words (``free``,
           the longest answer in bytes, default 500).
       * - ``multi``
         - Several of ``options``, from ``min`` to ``max``.
       * - ``questions``
         - Up to four ``questions``, each with ``text``, ``header`` (at most
           12 characters), two to four ``options`` (``label``, ``desc``)
           and ``multi``.

    The result names the outcome in words: the device that answered, the
    option or options chosen, or the owner's text. Questions follow the
    routing policy's ``questions`` rule; while the owner is at the
    computer, the result says so, and the agent asks in the conversation
    instead.

``start_task``
    Declares a task with ``title``, or shows the current turn as that task,
    and returns its id.

``report_progress``
    A milestone of the current task: ``step``, ``n`` and ``of`` (its place
    in the plan), ``pct``, ``state`` (``running`` or ``waiting``),
    ``task_id``.

``finish_task``
    Finishes the current task with ``text`` and ``state`` (``done``,
    ``failed`` or ``cancelled``). Start the text with the outcome: a card
    shows only its first 190 bytes. From 0.4.1 the server adds the idle
    time of the terminal, as for ``ask``, so that a task finished while the
    owner types does not alert or ring a phone.

``next_task``
    Takes the next task from a device, waiting up to ``wait_s`` seconds
    (at most 600), optionally only of ``thread``.

``messages``
    The owner's messages to the current task not yet taken, waiting up to
    ``wait_s`` seconds; it also says when the owner cancelled the task.

``inbox``
    Lists recent messages.

``send`` and ``task_input`` of version 0.1 are still accepted, as ``say``
and ``messages``. The descriptions of the tools ask the agent for short
texts and forbid secrets.
