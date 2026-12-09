==========
MCP server
==========

``anet-inbox mcp`` serves the Inbox to any MCP client over standard input
and output. Each tool call is one request to the running Inbox.

Adding the server
=================

Claude Code:

.. code-block:: sh

   claude mcp add anet-inbox -- anet-inbox mcp

Other clients take the same command, ``anet-inbox mcp``, as a stdio server.

Tools
=====

``notify``
    Sends a notice: ``text``, optional ``title`` and ``priority`` (0, 1 or
    2). A card shows about 190 bytes.

``ask``
    Asks the owner and waits for the outcome: ``question``, ``risk``,
    ``category``, ``options`` (for a choice), ``ttl_s``, ``detail``. The
    result is *allowed*, *denied*, *chosen* with the option, or *expired*,
    which the agent must treat as denied.

``send``
    Sends a plain message.

``next_task``
    Takes the next task from a device, waiting up to ``wait_s`` seconds
    (at most 600), optionally only of ``thread``.

``task_input``
    Reads follow-up messages for a task.

``report_progress``
    Reports the progress of a task: ``id``, ``step``, ``state``.

``finish_task``
    Finishes a task with ``text`` and ``state`` (``done``, ``failed`` or
    ``cancelled``). Start the text with the outcome: a card shows only its
    first 190 bytes.

``inbox``
    Lists recent messages.
