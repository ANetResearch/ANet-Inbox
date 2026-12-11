============
Command line
============

Every command reads the Inbox directory from ``ANET_INBOX_DIR`` (default
``~/.anet-inbox``) and the anet node's data directory from ``ANET_DATA_DIR``
or ``ANET_HOME`` (default ``~/.anet``).

Setup
=====

``anet-inbox install [--anet PATH] [--name NAME] [--lang en|zh] [--service] [--yes]``
    Declares the Inbox's capabilities on the node and restarts it once. See
    :doc:`../intro/install`.

``anet-inbox uninstall [--anet PATH] [--yes]``
    Withdraws the capabilities and restarts the node.

``anet-inbox serve``
    Runs the Inbox. Keep it running.

``anet-inbox status``
    The node, the devices, pending requests and the delivery queue.

``anet-inbox version``
    The version.

Messages
========

``anet-inbox notify [--pri 0|1|2] [--title T] [--thread T] TEXT``
    Sends a notice to every device. At most three urgent notices per thread
    in ten minutes; further ones are sent at normal priority.

``anet-inbox send TEXT``
    Sends a plain message to every device.

``anet-inbox ask [--risk 0|1|2] [--category C] [--option O]... [--ttl S] [--no-wait] TEXT``
    Sends a request and waits for its outcome. Exit status: 0 allowed or
    chosen, 1 denied, 2 expired, 3 no device can answer, 4 error.

``anet-inbox inbox [--thread T] [--follow]``
    Lists messages; ``--follow`` keeps printing new ones.

Tasks
=====

``anet-inbox tasks [list] [--state open|ended|all]``
    Lists tasks with their state, thread, title and last step.

``anet-inbox tasks next [--wait S] [--thread T]``
    Takes the next task.

``anet-inbox tasks input ID``
    Prints the follow-up messages of a task.

``anet-inbox tasks progress ID [STEP]``
    Reports progress.

``anet-inbox tasks finish ID [--failed] TEXT``
    Finishes a task with its result.

Devices
=======

``anet-inbox pair [--minutes N]``
    Opens a pairing window (1–10 minutes, default 3) and prints the pairing
    text.

``anet-inbox devices``
    Lists the device group.

``anet-inbox devices add AID --kind card|phone|desktop [--name N] [--features ask,result]``
    Adds a device by its AID.

``anet-inbox devices remove AID``
    Removes a device.

Routing
=======

``anet-inbox routing``
    Prints the routing policy in force (:doc:`../topics/routing`).

``anet-inbox routing set KEY=VALUE...``
    Changes it. Keys are dotted paths into the policy
    (``classes.card.progress``, ``quiet.card.from``,
    ``devices.<AID>.decisions``, ``card_budget.alerting``); a value that is
    JSON (``true``, ``10``, ``null``, a list) is taken as such, anything
    else as a string. ``null`` restores a default.

``anet-inbox routing reset``
    Restores the defaults.

``anet-inbox grants [--all]``
    Lists the grants in force (all with ``--all``).

``anet-inbox grants revoke ID``
    Ends a grant.

Agents
======

``anet-inbox hooks install claude [--settings PATH] [--yes]``
    Adds the Claude Code hooks. See :doc:`../topics/claude-code`.

``anet-inbox hooks uninstall claude [--settings PATH]``
    Removes them.

``anet-inbox hook permission|prompt|stop|notification``
    The hook programs; Claude Code calls them.

``anet-inbox mcp``
    The MCP server. See :doc:`../topics/mcp`.
