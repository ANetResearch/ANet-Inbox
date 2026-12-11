========
Tutorial
========

This tutorial pairs a device with an Inbox, sends a notice and answers a
request. It assumes an installed and running Inbox (:doc:`install`).

Pairing a device
================

Open a pairing window on the computer:

.. code-block:: sh

   anet-inbox pair --minutes 10

The command prints a pairing text::

   anet-inbox:1;aid=bafy…;code=K7Q2M9XW4D;name=Workstation;exp=1765280000

Enter the text on the device. On a Mac, ANet Local takes it under
*通讯 › 联系人 › 添加智能体* and registers the Mac's cards; ANetHi takes it as text
or as a QR code. The device
proves that it knows the code without sending it, and the Inbox adds it to
the group. The window closes when it expires.

A device can also be added by its AID, for example during development:

.. code-block:: sh

   anet-inbox devices add bafy… --kind card --name "Card AA74" --features ask

The device must then have the Inbox's AID among its contacts, marked as an
agent.

Sending a notice
================

.. code-block:: sh

   anet-inbox notify --pri 1 --title "Build" "The release build finished."

Priority 0 stores the notice without a signal, 1 shows it, and 2 also wakes
the device and vibrates. ``anet-inbox status`` shows the delivery state.

Asking for a decision
=====================

.. code-block:: sh

   anet-inbox ask --risk 1 --category write "Write 3 files in ~/project/src"

Every device that can answer shows the request with its options and the time
left. The command waits for the outcome and exits with status 0 when the
request was allowed, 1 when it was denied and 2 when it expired. An expired
request counts as denied.

Next steps
==========

* :doc:`../topics/claude-code` routes Claude Code's permission requests,
  questions and plan approvals to the devices, and the owner's messages back
  to the session.
* :doc:`../topics/requests` describes risk levels and what each kind of device
  may approve.
