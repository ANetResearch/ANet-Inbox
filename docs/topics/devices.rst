=======
Devices
=======

The device group
================

Each Inbox keeps the owner's device group: the devices that may answer its
requests and send tasks to its agents. A device belongs to the group when it
was paired with the Inbox (:doc:`contract`, section *Pairing*) or added with
``anet-inbox devices add``. Adding a device also puts its AID on the anet
node's allow list, so that the node accepts its calls.

Other contacts of the node, for example a friend's card, may send ``text``,
``voice``, ``quick`` and ``notice`` messages, which the Inbox passes to the
owner's devices as notices; only devices in the group may send tasks and
answers.

Kinds and limits
================

Every device has a kind, and the kind sets the default limits that the
Inbox applies before it sends a message. A fourth kind, ``registrar``, is a
device that only registers others (for example ANet Local on a Mac, which
registers its cards); it receives no messages. The Inbox shortens text at a
character boundary and ends it with an ellipsis; it never drops an option of
a request.

.. list-table::
   :header-rows: 1
   :widths: 34 22 22 22

   * - Limit
     - ``card``
     - ``phone``
     - ``desktop``
   * - Text, bytes
     - 191
     - 16000
     - 16000
   * - Request summary, bytes
     - 120
     - 16000
     - 16000
   * - Options of a request
     - 3
     - 8
     - 8
   * - Bytes per option
     - 18
     - 64
     - 64
   * - Details, bytes
     - none
     - 4096
     - 4096
   * - Highest risk it may approve
     - 1 (medium)
     - 2 (high)
     - 2 (high)

A device without details receives the title folded into the text, and a
request without its reason, detail and preview; its answers may allow only
once.

Features
========

A device declares the features it handles (``ask``, ``result``, ``status``,
``read``, ``context``, ``voice``, in contract 1.1 ``task``, ``question``,
``multi`` and ``pull``, in contract 1.2 ``session``, ``transcript`` and
``resume``, and for cards ``quiet`` and ``question.voice``).
The Inbox adapts every message to them; see :doc:`contract`, section
*Features*. The program that registers a card (ANet Local, or ``anet-inbox
devices add``) declares the features of its firmware: ``ask`` for firmware
0.5, and ``ask``, ``quiet`` and ``question.voice`` from firmware 0.6.0.

Versions
========

Each device has a contract version: the one it named when it was paired,
or declared later with the query ``hello``, which also replaces its
features, limits and name. A device that has named none is a device of
contract 1.0 and receives exactly what contract 1.0 defines. With
``hello``, a device may lower the highest risk it may approve, never raise
it; a registrar declares for the devices it registered.

Per-device switches
===================

The routing policy can switch decisions, lifecycle messages, progress and
conversation on or off for one device, over the switches of its class
(:doc:`routing`).

Removing a device
=================

.. code-block:: sh

   anet-inbox devices remove <AID>

The device leaves the group. Its AID stays on the node's allow list when the
node had it there before the device was added.
