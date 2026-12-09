============================
ANet Inbox 0.1 documentation
============================

ANet Inbox connects the agents that run on a computer (Claude Code, MCP
clients, scripts) with the owner's devices: ANet Card, the ANetHi phone
application and the desktop applications. Agents send notices, ask for
decisions and receive tasks; devices show them, answer them and send new
instructions. Every exchange travels between ANet nodes through the anet
daemon, so devices and agents need no shared network and no open ports.

The Inbox is a separate program beside the anet daemon. The daemon carries
signed capability calls between nodes; the Inbox keeps the conversation,
the device group, the requests and their outcomes.

Getting help
============

* Read the :doc:`intro/overview` for the model and the vocabulary.
* Report problems at https://github.com/ANetResearch/ANet-Inbox/issues.

First steps
===========

.. toctree::
   :caption: First steps
   :hidden:

   intro/overview
   intro/install
   intro/tutorial

:doc:`intro/overview`
    What the Inbox does and how it relates to the anet daemon and the devices.

:doc:`intro/install`
    Installing the Inbox beside an anet node.

:doc:`intro/tutorial`
    Pairing a device, sending a notice and answering a request.

Basic concepts
==============

.. toctree::
   :caption: Basic concepts
   :hidden:

   topics/contract
   topics/devices
   topics/requests
   topics/tasks
   topics/delivery
   topics/members

:doc:`topics/contract`
    Contract 1.0: the capability calls and message kinds that every device
    and Inbox exchange.

:doc:`topics/devices`
    The owner's device group, pairing, features and per-device limits.

:doc:`topics/requests`
    Approvals and choices, risk, scopes, arbitration and expiry.

:doc:`topics/tasks`
    Instructions sent from devices to agents, progress and results.

:doc:`topics/delivery`
    The delivery queue, retries and receipts.

:doc:`topics/members`
    Several computers: a desktop that belongs to another Inbox, and the panel.

Agents
======

.. toctree::
   :caption: Agents
   :hidden:

   topics/claude-code
   topics/scheduler
   topics/mcp

:doc:`topics/claude-code`
    Approving Claude Code permission requests from a device.

:doc:`topics/scheduler`
    Starting Claude Code, or another program, for each task from a device.

:doc:`topics/mcp`
    The MCP server for any MCP client.

Reference
=========

.. toctree::
   :caption: Reference
   :hidden:

   reference/cli
   reference/local-api
   reference/files
   news

:doc:`reference/cli`
    Every command of ``anet-inbox``.

:doc:`reference/local-api`
    The HTTP interface on the local socket.

:doc:`reference/files`
    Files and directories the Inbox reads and writes.

:doc:`news`
    Release notes.
