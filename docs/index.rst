============================
ANet Inbox 0.4 documentation
============================

ANet Inbox connects the agents that run on a computer (Claude Code, MCP
clients, scripts) with the owner's devices: ANet Card, the ANetHi phone
application and the desktop applications. Agents send notices, ask for
decisions and receive tasks; devices show them, answer them and send new
instructions. Every exchange travels between ANet nodes through the anet
daemon, so devices and agents need no shared network and no open ports.
The one exception is the ring of a phone (:ref:`ring`): a sealed alert
that the Inbox posts over HTTPS to the phone's push relay, on a host the
routing policy names, and that only the phone can open.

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
    Installing a release or building from source beside an anet node.

:doc:`intro/tutorial`
    Pairing a device, sending a notice and answering a request.

Basic concepts
==============

.. toctree::
   :caption: Basic concepts
   :hidden:

   topics/contract
   topics/sessions
   topics/devices
   topics/routing
   topics/requests
   topics/tasks
   topics/delivery
   topics/members
   topics/collaborators

:doc:`topics/contract`
    Contract 1.3: the capability calls and message kinds that every device
    and Inbox exchange, the session queries, and how each receiver's
    version is respected.

:doc:`topics/sessions`
    Following sessions as they change: cursors, waiting reads, presence,
    subtasks and the copies of ANet One sessions.

:doc:`topics/devices`
    The owner's device group, pairing, versions, features and per-device
    limits.

:doc:`topics/routing`
    The owner's routing policy: switches, agent rules, quiet hours, the card
    budget, masking of secrets and retention.

:doc:`topics/requests`
    Approvals, confirmations, questions and choices; risk, scopes, grants,
    arbitration and expiry.

:doc:`topics/tasks`
    Tasks from devices and from agents, turns, progress, the owner's texts
    and results; starting work in a project and delegating between the
    owner's computers.

:doc:`topics/delivery`
    The delivery queue, held and coalesced entries, devices that fetch,
    retries, receipts and retention.

:doc:`topics/members`
    Several computers: a desktop that belongs to another Inbox, the mirror
    of its tasks, the query proxy and the panel.

:doc:`topics/collaborators`
    Collaborator grants: another person's Inbox working with named threads,
    at most low risk, for at most 30 days.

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
