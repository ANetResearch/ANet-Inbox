========
Delivery
========

Every message to a device goes through the delivery queue in the Inbox's
database, one entry per device, after the routing policy has decided which
devices receive it and how (:doc:`routing`). The queue survives restarts.

Held and coalesced entries
==========================

An entry may wait before it is sent:

* a request held during a device's quiet hours waits until they end, and
  is withdrawn if the request is decided or expires before;
* progress of a task waits for the least interval of its device class
  since the previous progress of that task; a newer progress entry
  replaces one that still waits, and the task's result withdraws it.

Devices that fetch
==================

A device that declared ``pull`` is never called. Its entries wait in the
queue until it fetches them with the query ``sync``; the cursor it sends
with the next ``sync`` acknowledges what it received, and entries returned
without acknowledgement are returned again. Entries a device never fetches
are removed after 30 days. A phone of this kind may be woken without
content when a request or an alerting message waits for it
(:ref:`phone-wake`).

Sending
=======

The Inbox hands each entry to the anet node as a ``message.send/1`` call and
records the node's task. Entries for one device are sent in order; entries
for different devices are sent at the same time, in two groups. Cards and
phones form the first group and computers the second, which starts when the
first has been handed over or after at most 3 seconds. A computer that
receives a request may wake the cards on its network at once, and the cards'
copies must then already be waiting at the hub. The node delivers it through the hub when the
device next connects; a card connects every few seconds while it waits for
an answer and less often otherwise.

The Inbox reads the node's task every two seconds until it ends:

* completed: the device's acknowledgement is stored with the entry
  (*done*);
* refused for a reason that a retry cannot change (for example
  ``not_allowed``, ``capability_not_public``, ``too_large`` or a validation
  code): the entry fails;
* any other failure: the entry is sent again after 5 s, 15 s, 1 min, 5 min,
  15 min, 30 min and then every hour.

When a request is decided or expires, the entries of that request that were
not yet sent are withdrawn. A close (the notice that a request was decided or
expired) is retried for 10 minutes after the request's expiry at most: after
that every device treats the request as expired by its own clock, and further
attempts only add to the mailbox of a device that is not collecting it.

Receipts
========

Each acknowledgement is signed by the device's node and verified by the
Inbox's node. ``anet-inbox status`` shows the queue by state.

Retention
=========

Delivered entries are removed after two days. Messages, decided requests
and ended tasks are kept for ``retention.content_days`` (30 by default), the
audit trail and ended grants for ``retention.audit_days`` (90); either may
be set to 0 to keep everything (:doc:`routing`). The Inbox prunes once an
hour.
