========
Overview
========

Parts
=====

anet daemon
    The ANet node of a computer. It holds the node's identity (an AID),
    reaches other nodes through the ANet hub and carries capability calls
    between them. Each call is signed by the caller and answered with a
    signed receipt.

ANet Inbox
    A program beside the daemon, on the computer where the agents run. It
    provides the capabilities of :doc:`../topics/contract` on the node, keeps
    a database of messages, requests and tasks, and offers agents a command
    line, an MCP server and a local HTTP interface.

Devices
    ANet Card, the ANetHi application and the desktop applications. Each
    device is an ANet node of its own, with its own AID. A device that is
    paired with an Inbox belongs to the owner's device group of that Inbox.

Agents
    Programs on the computer that use the Inbox: Claude Code through its
    hooks, any MCP client through ``anet-inbox mcp``, and scripts through the
    command line.

Flow
====

An agent that needs a decision calls the Inbox (for example ``anet-inbox
ask``). The Inbox writes the request to its database and sends it as a
``message.send/1`` call to every device in the group that can show it. The
first valid answer that reaches the Inbox decides the request; the Inbox
returns the outcome to the agent and tells the other devices that the request
is closed. A request that nobody answers before it expires is denied.

A device that sends an instruction to the Inbox (a voice message from a
card, a task from ANetHi) creates a task. An agent takes the task, may report
progress, and finishes it with a result that the Inbox sends back to the
devices.

Identity
========

Every device and every Inbox has its own AID. The Inbox accepts calls only
from AIDs in its device group, and the devices accept calls only from their
contacts. Pairing adds both sides at once; see :doc:`../topics/devices`.

What the Inbox does not do
==========================

* It does not run agents and does not decide on their behalf. A request that
  no device can answer is reported to the agent as unanswerable.
* It does not store or forward content outside the owner's device group.
* It does not change the anet daemon. It declares its capabilities in the
  node's configuration and restarts the node once at installation.
