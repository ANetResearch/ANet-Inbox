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
    :doc:`../intro/install`. With ``--service`` (the default on macOS) the
    Inbox starts at login; an Inbox outside ``~/.anet-inbox`` has a login
    service of its own, named after a hash of its directory.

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

``anet-inbox ask [--risk 0|1|2] [--category C] [--option O]... [--choice | --question | --multi] [--free N] [--task ID] [--ttl S] [--no-wait] TEXT``
    Sends a request and waits for its outcome. ``--choice`` asks for one of
    the options, ``--question`` for an option or the owner's own words (at
    most ``--free`` bytes, default 500), ``--multi`` for several options;
    ``--task`` names the task the request belongs to. Exit status: 0
    allowed, chosen or answered, 1 denied, 2 expired, 3 no device can answer
    or the owner is at the computer (a question while present), 4 error.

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

Agent tasks (:ref:`agent-tasks`), for scripts and agents without hooks:

``anet-inbox task start [--thread T] TITLE``
    Declares a task and prints its id. The default thread is
    ``cli:<directory>``.

``anet-inbox task step ID [--n N --of M] TEXT``
    Reports a milestone.

``anet-inbox task say ID TEXT``
    Sends a message to the owner about the task.

``anet-inbox task finish ID [--failed | --cancelled] TEXT``
    Finishes the task with its result.

``anet-inbox task cancel ID``
    Cancels the task.

``anet-inbox task followup ID``
    Starts the owner's messages held for an ended turn of a session as a
    new task (:doc:`../topics/claude-code`).

``anet-inbox messages [--wait S] ID``
    Prints the owner's messages to a task not yet taken, waiting up to
    ``S`` seconds for one.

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

``anet-inbox policy``
    Prints the session switches of contract 1.2 (``sessions``,
    ``prompts``, ``transcripts``, ``transcripts_tool_output``, ``resume``)
    for the Inbox and as they apply to each device
    (:ref:`session-switches`).

``anet-inbox policy set KEY VALUE [--class card|phone|desktop | --device NAME]``
    Sets one session switch for the Inbox, a class of devices or one
    device (by name or AID). ``VALUE`` is ``true`` or ``false``; for
    ``transcripts`` it is ``off`` or ``compact``. ``null`` restores the
    default. ``transcripts.tool_output`` is accepted for
    ``transcripts_tool_output``. Examples::

       anet-inbox policy set transcripts compact
       anet-inbox policy set resume true --device iPhone
       anet-inbox policy set prompts false --class desktop

    The same changes can be made with ``anet-inbox routing set``, for
    example ``routing set classes.phone.resume=true``.

``anet-inbox grants [--all]``
    Lists the grants in force (all with ``--all``): scope grants and
    collaborator grants.

``anet-inbox grants add AID --label L --thread T [--thread T]... --may view,answer,message,submit [--days N] [--yes]``
    Makes a collaborator grant (:doc:`../topics/collaborators`) for 1 to 30
    days (7 by default), after printing it and asking for confirmation.

``anet-inbox grants revoke ID``
    Ends a grant.

Other Inboxes
=============

See :doc:`../topics/members`.

``anet-inbox upstreams [list]``
    The Inboxes this computer belongs to, owner's or another person's.

``anet-inbox upstreams join TEXT``
    Joins another Inbox of the owner's with the pairing text it shows.

``anet-inbox upstreams add AID [--name N] [--peer]``
    Records an upstream whose group this computer joined otherwise;
    ``--peer`` for another person's Inbox that gave this computer a
    collaborator grant.

``anet-inbox upstreams remove AID``
    Leaves an upstream and deletes its mirror.

``anet-inbox upstreams hello AID``
    Declares this Inbox to an upstream as a desktop of its contract, with
    the features that the owner's application asked for before. The Inbox
    also does this by itself when it starts, and hourly, while its last
    declaration differs from what this version declares.

``anet-inbox upstreams tasks [AID] [--state open|ended|all] [--refresh]``
    Mirrored tasks; ``--refresh`` reads the upstream's list first.

``anet-inbox upstreams task AID ID [--refresh]``
    One mirrored task with its conversation.

``anet-inbox computers [list]``
    The owner's other computers (1.3): the Inboxes this computer belongs
    to and the desktops of this Inbox's group, with whether this computer
    accepts work from their agents.

``anet-inbox computers accept NAME|AID on|off``
    Turns the switch *accept work from agents on* that computer on or off
    (off by default). While it is on, the agents on that computer may
    delegate subtasks to this one (:ref:`delegation`). Removing the
    computer turns it off.

Agents
======

``anet-inbox hooks install claude [--profile decisions,progress,messages] [--settings PATH] [--dry-run] [--json] [--yes]``
    Adds the Claude Code hooks of the chosen profiles (default: all three)
    after printing what changes and asking for confirmation; keeps a backup
    of the settings file. See :doc:`../topics/claude-code`.

``anet-inbox hooks uninstall claude [--settings PATH] [--dry-run] [--json] [--yes]``
    Removes the Inbox's hooks in the same way.

``anet-inbox hooks status claude [--settings PATH] [--json]``
    Reports the installed profiles and entries, the program they call, the
    MCP registration, Claude Code's version and whether the Inbox runs.
    Changes nothing.

``anet-inbox hook EVENT [--messages]``
    The hook programs; Claude Code calls them. ``EVENT`` is
    ``permission``, ``question``, ``plan-approval``, ``elicitation``,
    ``prompt``, ``todo``, ``post``, ``notification``, ``stop``,
    ``stop-failure`` or ``session-end``.

``anet-inbox mcp``
    The MCP server. See :doc:`../topics/mcp`.

``anet-inbox mcp install claude [--scope user|project] [--file PATH] [--claude PATH] [--dry-run] [--json] [--yes]``
    Registers the MCP server with Claude Code after printing what changes
    and asking for confirmation.

``anet-inbox mcp uninstall claude [--scope user|project] [--file PATH] [--claude PATH] [--dry-run] [--json] [--yes]``
    Removes the registration.
