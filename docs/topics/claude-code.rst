===========
Claude Code
===========

The Inbox connects Claude Code to the owner's devices in two ways: hooks,
which Claude Code runs at fixed points of a session, and the MCP server
(:doc:`mcp`), whose tools the agent calls itself. Both change Claude Code's
settings. They are therefore never installed automatically: each is added
only by the commands below, after the owner has seen exactly what changes
and confirmed it.

The hooks are written for Claude Code 2.1.339 and verified with it.

Profiles
========

The hooks come in three profiles, chosen at installation.

.. list-table::
   :header-rows: 1
   :widths: 16 84

   * - Profile
     - Effect
   * - ``decisions``
     - Permission requests, questions, plan approvals and simple requests
       of MCP servers go to the owner's devices; the answer returns to
       Claude Code. Without an answer, Claude Code asks at the terminal.
   * - ``progress``
     - Each turn of a session is a task, shown on the devices when it runs
       long, asks a decision or reaches a milestone of the agent's own
       plan; it ends with the turn's result.
   * - ``messages``
     - The owner's messages to the session reach Claude at its next tool
       call or at the end of the turn, and wait for the next turn once the
       turn has ended. This profile includes the turn hooks of
       ``progress``.

Installing the hooks
====================

.. code-block:: sh

   anet-inbox hooks install claude --profile decisions,progress,messages

The default profile set is all three. The command reads the settings file
(``~/.claude/settings.json``, or ``$CLAUDE_CONFIG_DIR/settings.json``;
``--settings`` names another, for example a project's
``.claude/settings.json``), prints the file, every entry of the Inbox it
removes, every entry it adds with its command, profile and timeout, and the
name of the backup it keeps, and asks for confirmation. Every other entry
and setting of the file is kept. An entry belongs to the Inbox when its
command runs a program named ``anet-inbox`` with the argument ``hook``;
installing again replaces exactly these entries, so that a change of
profiles is one installation.

``--dry-run``
    Prints the change and changes nothing.

``--json``
    Prints the change as JSON (``settings``, ``backup``, ``remove``,
    ``add``, ``commands``), for an application that shows its own
    confirmation, such as ANet One.

``--yes``
    Does not ask; for an application that has asked the owner already.

``anet-inbox hooks uninstall claude`` removes the Inbox's entries in the
same way, with a backup. Sessions started after a change use it.

When ``ANET_INBOX_DIR`` names an Inbox directory other than
``~/.anet-inbox`` at installation, each command carries it.

The hooks
=========

.. list-table::
   :header-rows: 1
   :widths: 22 24 12 42

   * - Event
     - Matcher
     - Profile
     - Action
   * - ``PermissionRequest``
     - ``*``
     - decisions
     - An approval request; the answer allows or denies the tool.
   * - ``PreToolUse``
     - ``AskUserQuestion``
     - decisions
     - The questions as a request; the answers return as the tool's own.
   * - ``PreToolUse``
     - ``ExitPlanMode``
     - decisions
     - A plan approval with the plan's text.
   * - ``Elicitation``
     - ``*``
     - decisions
     - A request of an MCP server with one field.
   * - ``UserPromptSubmit``
     - (none)
     - progress
     - A turn starts; with ``messages``, the messages held since the last
       turn are given with the prompt.
   * - ``PostToolUse``
     - ``TodoWrite|TaskCreate|TaskUpdate``
     - progress
     - The agent's plan becomes milestones (in the background).
   * - ``Notification``
     - ``idle_prompt``, ``agent_needs_input``, elicitation dialogs
     - progress
     - Ends a turn that never stopped; reports that the agent needs the
       owner at the computer (in the background).
   * - ``Stop``
     - (none)
     - progress
     - The turn ends with Claude's last message; with ``messages``, a
       pending message keeps the turn going.
   * - ``StopFailure``
     - (none)
     - progress
     - The turn fails, naming the error of the model service (in the
       background).
   * - ``SessionEnd``
     - (none)
     - progress
     - An open turn is cancelled and its requests withdrawn.
   * - ``PostToolUse``
     - ``*``
     - messages
     - The owner's messages are given with the tool's result; the tool
       becomes the session's latest activity.

The hooks that wait for an answer have a timeout one minute above the life
of an interactive request (``ask_ttl_s``, default 300 s); while they wait,
the terminal shows *Waiting for the owner's answer on their devices (ANet
Inbox)*. A waiting hook that is ended by a signal withdraws its request
from the devices, and the end of a session withdraws the session's open
requests. Every hook gives no output when the Inbox is not running, so that
Claude Code behaves as without it.

What the hooks read
-------------------

From every hook input the hooks read ``session_id`` (the session), ``cwd``
(its working directory and thread), ``transcript_path`` (the session's
transcript file) and, with ``UserPromptSubmit``, ``prompt`` (at most
16 KiB of it) and ``prompt_id``; further, per event, the tool's name and
input, Claude's last message, the notification's type and the error of the
model service. The Inbox keeps, on this computer only, the session id and
the transcript path (to read the transcript and to resume the session; the
devices see only the session key), the masked prompt of each turn (at most
1000 bytes) and the latest activity.

Decisions
=========

Permission requests
-------------------

.. list-table::
   :header-rows: 1
   :widths: 30 70

   * - Outcome on the device
     - Decision in Claude Code
   * - Allowed
     - The tool runs.
   * - Denied
     - The tool does not run; Claude receives the reason: *The owner
       denied this on <device>.*, followed by *Note from the owner:
       <note>* when the answer carries the owner's note (at most 500
       bytes). The note is the ``message`` of the hook's decision; for
       ``PreToolUse`` hooks it is the ``permissionDecisionReason``.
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
directory, with secrets masked (:doc:`routing`).

A request of at most medium risk also offers the scope ``session`` to the
devices of contract 1.2: allowed for the session, the same tool is allowed
without asking for the rest of the session, and for Bash only the exact
same command. The grant ends with the session (``SessionEnd``) and is
listed by ``anet-inbox grants``.

Questions
---------

When Claude asks the owner with ``AskUserQuestion``, the hook sends the
questions (one to four, each with two to four suggested answers) as one
request. A device shows one question as a choice, with *Skip*; several
questions reach phones and desktops that answer them, and others as a
notice. The answer returns to Claude Code as the tool's own answers: the
label chosen, several labels separated by commas, or the owner's own words,
up to 500 bytes. *Skip*, an expired request, or a request the routing
policy does not send leaves the question to the terminal.

Plan approvals
--------------

When Claude leaves plan mode with ``ExitPlanMode``, the hook sends a plan
approval: the summary *Approve plan: <first line of the plan>* and the
plan's text (from the plan file Claude Code names, which is read only when
it is a regular Markdown file; at most 4096 bytes on phones and desktops;
cards show the summary only). *Approve plan* lets
Claude Code leave plan mode; *Keep planning* keeps it there and tells
Claude that the owner chose to keep planning, on which device. Without a
plan text to show, no request is sent.

Requests of MCP servers
-----------------------

An MCP server may ask the user for input (elicitation). When the form has
exactly one field, the hook sends it to the devices: a choice of at most
seven values, yes or no, a short text, or a number. The answer returns as
the user's response, *Decline* as a refusal. Other forms, and requests for
a web address, stay with Claude Code's own dialog.

Questions, plan approvals and these requests reach the devices only while
the owner is away from this computer; permission requests always do. Both
are switches of the routing policy (``agents[].questions`` and
``agents[].approvals``: ``always``, ``away`` or ``never``; :doc:`routing`).

Claude Code 2.1.339 disables ``AskUserQuestion`` and ``ExitPlanMode`` in
headless runs (``claude -p``); a headless agent asks with the MCP tool
``ask``.

.. _claude-presence:

Presence
========

The owner counts as present at this computer, and requests sent only while
the owner is away stay at the terminal, when:

* a desktop application reported the owner's presence and the report is
  still in force (``POST /v1/presence``), or
* the terminal of the session received input within ``away_after_s``
  seconds (default 120).

A headless run (``ANET_INBOX_HEADLESS=1``, the scheduler) always counts as
away, and so does a session whose terminal cannot be read. The hook finds
the terminal of the process that runs Claude Code and reads the time of
its last input, the idle time that ``w`` shows; nothing is recorded and
nothing leaves the computer. This reading has been verified on Linux; on
macOS it uses the same property of terminal devices. ``away_after_s: 0``
turns the terminal signal off.

Turns and progress
==================

A turn starts when the owner submits a prompt; its title is the first line
of the prompt, with secrets masked. A turn is a provisional task: it
reaches the devices only when it runs longer than ``visible_after_s``
(default 120 s), asks a decision, or reaches a milestone. A short exchange
at the computer does not alert the devices; devices of contract 1.2 still
find it among the session's turns (:ref:`sessions`).

Each turn has a number in its session and an origin. A prompt that Claude
Code's harness injected, such as the ``<task-notification>`` of a
background task that finished, is a turn of origin ``system``: its title is
the notification's summary, or *Background task finished*, and its text is
not kept. Other prompts are of origin ``owner``; their masked text, at most
1000 bytes, travels to the devices as the routing policy's switch
``prompts`` allows (:ref:`session-switches`).

The latest tool Claude ran (``PostToolUse``, profile ``messages``) is the
session's activity, ``Name: label`` (for Bash the command's description or
its first line, for file tools the path relative to the working directory,
for searches the pattern, for web fetches the host), masked, at most 120
bytes. Devices see it in the session queries while a turn is open, and as
a progress step where the agent rule asks for every step.

Milestones come from the agent's own plan, never from single tool calls:
when an item of the plan is in progress (``TaskUpdate``, or ``TodoWrite``
in earlier versions), the devices receive its subject and its place,
``2/5``. The routing policy coalesces them per device class.

The turn ends with ``Stop``: its result is Claude's last message, at most
1500 bytes; it alerts phones only while the owner is away from the
terminal (:ref:`presence <claude-presence>`). ``StopFailure`` fails it with
the error of the model service; from 0.4.1 it reports the terminal's idle
time as ``Stop`` does, so that a failure while the owner types alerts no
phone. ``finish_task`` of the MCP server does the same.

Phones that the Inbox rings (feature ``ring``, :ref:`phone-ring`) hear a
finished or failed turn, a request and an agent that needs the owner at
the computer only while the owner is away from this terminal. A request
made while the owner is present rings the phone later, once the owner has
been away for ``away_after_s`` and the request still waits. The command of
a ``Bash`` or ``PowerShell`` approval travels with the request, so that a
phone may offer to allow it from its banner when the request text is the
whole command.
A turn that was interrupted and never stopped ends silently when Claude
Code reports that it waits for a prompt, if it was not yet shown; a turn
already shown ends with the next ``Stop``. When the session ends, an open
turn is cancelled and its open requests are withdrawn.

The owner's messages
====================

A message the owner sends to a turn (a reply on a card, in ANetHi or in
ANet One) reaches Claude as follows:

#. During the turn, with the result of Claude's next tool call
   (``PostToolUse``).
#. At the end of the turn, when it arrived after the last tool call:
   Claude continues with it (``Stop``).
#. After the turn has ended, the message waits for the session's next
   prompt and is given with it (``UserPromptSubmit``). The task shows the
   number of messages waiting (``held``); the owner may instead start them
   as a new task (``anet-inbox task followup ID``, ``POST
   /v1/tasks/{id}/followup``), which the scheduler or an agent then takes.

Claude receives each message as *Message from the owner (<device>):
<text>*. Claude Code presents text from hooks as information relayed by
the hook, not as input typed at the terminal; Claude may act on it or
confirm it at the terminal.

An idle session is not woken. Claude Code 2.1.339 can wake an idle session
from a background hook, but presents the text as a system notification
that is not the user's input; a message therefore waits for the next
prompt. Once the session has ended, a message to one of its turns follows
the rule for ended tasks (:doc:`tasks`).

Status
======

.. code-block:: sh

   anet-inbox hooks status claude [--settings PATH] [--json]

reports, without changing anything: the settings file and whether it
exists; each profile as ``installed``, ``partial`` or ``absent``; the
Inbox's entries; the program they call and whether it exists; whether the
entries are exactly those this version installs (``current``); the MCP
registration (``mcp``: the configuration file, ``registered``, the command,
``current``); Claude Code's path and version (``claude``, or null); and
whether the Inbox is running (``inbox_running``).

Transcripts
===========

When the owner's switch ``transcripts`` is ``compact`` for a device
(:ref:`session-switches`), the device may read a session as compact
entries (:ref:`sessions`). The Inbox reads them from Claude Code's own
transcript, the file at ``transcript_path``, when the device asks; it keeps
an index of where each entry's records are in the file, never their
content. The mapping, written for Claude Code 2.1.339:

* the owner's prompts are entries ``user``; text that the harness injected
  (task notifications, system reminders, command output, compaction
  summaries) is an entry ``event`` with a short label, never its text;
* the text blocks of one assistant message, written as several records,
  are one entry ``agent``; thinking is left out;
* each tool call is one entry ``tool`` with a label as for the activity
  and the state its result gave it: ``done``, ``error``, or ``denied``
  when the owner or a permission rule rejected it; the result's content is
  shown only in the query ``entry``, and only with the switch
  ``transcripts_tool_output``;
* records of subagents written into the session's file are marked ``sub``;
  the separate files Claude Code writes for subagents are not read;
* a record written twice counts once; a file that Claude Code rewrites is
  read again and its entries keep their numbers;
* the entries follow the turns by the prompt's id (``promptId``), or by
  the time of the prompt for records without one.

Every text is masked by the Inbox's redaction rules on the way out
(:ref:`redaction`). The mapping follows the rules of the transcript reader
of Happy (MIT licence, Copyright (c) 2026 Happy Coder Contributors),
reimplemented for the Inbox.

A transcript holds the owner's conversation with Claude, including what
tools read and printed. Turned on, it leaves the computer in the compact
form above, through the owner's own node, to the devices the switch names;
the switch is off by default.

Resuming a session
==================

With the switch ``resume`` on for a device, the owner may continue an ended
session from it (:ref:`resume`). The Inbox runs ``claude -p --resume
<session id> --permission-mode default`` in the session's working
directory, with the owner's text on standard input, the environment of the
scheduler's runs without a task (``ANET_INBOX_HEADLESS=1``,
``ANET_INBOX_THREAD``, ``ANET_INBOX_AGENT``, ``ANET_INBOX_DIR``), and, in a
settings file of its own, the Inbox's hooks that the user's and the
project's settings do not already run. The run's output is discarded; its
hooks open the session's next turn, and its permission requests reach the
devices, as in any headless run. One run per session at a time; a session
that has not ended and reported within ten minutes counts as held by its
terminal and is not resumed. A run ends after the scheduler's time limit
(``scheduler.minutes``, default 30), through its own process group. The
scheduler's ``path``, ``model`` and ``args`` apply when they are set;
otherwise ``claude`` is found on ``PATH``. The scheduler itself need not be
enabled.

Headless runs and the scheduler
===============================

Set ``ANET_INBOX_HEADLESS=1`` for runs without a person at the terminal,
such as ``claude -p`` in a scheduled job. Requests then live 30 minutes, a
request that expires is a denial, and the owner counts as away. The
scheduler sets it, and binds the run to its task with ``ANET_INBOX_TASK``:
requests, milestones and the owner's messages then belong to that task,
and the turn hooks leave its lifecycle to the scheduler (:doc:`scheduler`).

Environment
===========

``ANET_INBOX_HEADLESS``
    ``1`` for a headless run.

``ANET_INBOX_TASK``
    The task a run works on (set by the scheduler).

``ANET_INBOX_THREAD``
    The thread of the session's messages. Default ``claude:<directory>``,
    with characters other than letters, digits, ``.``, ``_`` and ``-``
    replaced by ``-``.

``ANET_INBOX_AGENT``
    The agent name shown on devices. Default ``Claude Code``.

``ANET_INBOX_DIR``
    The Inbox directory, when it is not ``~/.anet-inbox``.

``ANET_INBOX_LONG_TURN_S`` of version 0.1 is no longer read; the routing
policy's ``visible_after_s`` replaces it.

What leaves the computer
========================

Through the owner's own node, to the owner's own devices only: turn titles,
questions and their suggested answers, plan texts, the tool input of
permission requests (for a file write, the text to be written, at most
4096 bytes), Claude's last message of a turn, the subjects of the agent's
plan items, the prompt of each turn and the latest activity (as the switch
``prompts`` allows; never to cards), and, only where the switch
``transcripts`` is on, the compact transcript, all with secrets masked. The
hooks never read the transcript; the Inbox reads it when a device with the
switch asks. Of a tool's output the hooks read only the plan tools'
replies, and never send it; the Inbox sends a tool's output only with the
switch ``transcripts_tool_output``. Nothing is sent anywhere else.
