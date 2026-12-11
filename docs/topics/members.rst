=================
Several computers
=================

An owner may run an Inbox on several computers, for example on a Linux
server where the agents work and on a Mac. The Mac's Inbox can then join the
server's device group as a *desktop* device: the server's requests, notices
and results reach the Mac as they reach the cards, and the owner answers them
on whichever device is at hand. The first valid answer decides.

Joining
=======

On a Mac with ANet Local, pasting the server's pairing text into ANet Local
(*Contacts*, *Add agent*) registers the cards and, when an Inbox runs on the
Mac, the Mac itself as a desktop with the features ``ask``, ``result`` and
``status``. ANet Local then records the server as an *upstream* of the Mac's
Inbox (``POST /v1/upstreams``) and puts the server's node on the Mac node's
allow list, so that the server may call the Mac's ``message.send/1``.

Elsewhere, the same takes two steps: on the server,
``anet-inbox devices add AID --kind desktop --features ask,result,status``
with the AID of the second computer's node; on the second computer,
``POST /v1/upstreams`` with ``{"aid": ..., "name": ...}``.

What the member does
====================

The member keeps the upstream's asks, notices and results apart from its own
(table ``remote``):

* An ask waits until it is answered, closed by the upstream or expired.
* A ``close`` from the upstream marks the ask as decided and records who
  decided it.
* A ``status`` replaces the previous status of the same task.

The owner's answer goes back to the upstream as a ``message.send/1`` call of
kind ``answer`` through the delivery queue. The upstream's acknowledgement
tells whether the answer decided the request (``accepted``) or arrived after
another device's (``closed``, with ``by``).

An upstream is not an owner device of the member: it cannot submit tasks or
queries to it. The member, being a device of the upstream's group, may
query the upstream: ``POST /v1/upstreams/{aid}/query`` passes an
``inbox.query/1`` call (for example ``{"op": "tasks"}``) through the
member's node and returns the upstream's answer, so that a desktop
application shows the upstream's tasks beside its own.

A member registered as a desktop of contract 1.0, as ANet Local registers a
Mac, receives from the upstream exactly what contract 1.0 defines; the
fields of 1.1 reach it only after it declares 1.1 with ``hello``.

The panel
=========

``GET /v1/panel`` (:doc:`../reference/local-api`) returns what a menu bar or
a window shows: the open requests of this Inbox and of its upstreams (highest
risk first, decided ones for one more minute), the recent notices and
results, and the upstreams. With ``since`` and ``wait`` the call returns as
soon as anything changes. ``POST /v1/panel/answer`` answers a request;
allowing a high-risk request requires ``"hold": true``, which the interface
sets only after a press and hold. Besides ``choice``, the answer may carry
the fields of contract 1.1 (``choices``, ``values``, ``text``, ``scope``,
``until``, ``auth``) and ``via``: ``panel`` by default, ``remote-control``
for an answer relayed from a phone, which may allow at most medium risk. ``POST /v1/panel/send`` sends a one-line
instruction to this Inbox or to an upstream.

ANet Local shows the panel in its menu bar and uses the change signal to wake
the cards on the local network, so that they fetch the request from the hub
at once instead of at their next scheduled poll. The wake signal carries no
content.
