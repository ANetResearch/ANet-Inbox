========
Requests
========

A request (kind ``ask``) asks the owner to decide before an agent goes on.

Types
=====

``approval``
    Option 0 allows and the option named by ``deny`` denies. Without options
    of its own, an approval offers *Allow once* and *Deny*.

``choice``
    Two to eight options; ``deny`` names the option that declines.

``context``
    A request to see context held on a phone. Reserved for ANetHi.

Risk
====

Every request carries a risk: 0 low, 1 medium, 2 high. A request whose
``kind`` is ``p0raw`` (raw private content would leave the owner) is high
risk whatever its stated risk.

Each device kind has a highest risk it may approve (:doc:`devices`). A card
may deny any request but approve at most medium risk, because it cannot tell
who holds it. A phone or desktop approves a high-risk request only with a
press and hold (``hold``) and only for this once.

Scopes
======

An allowing answer may carry a scope:

``once``
    This action only. The default, and the only scope at high risk and on
    devices without details.

``task``
    Every action of the same kind in the current task.

``timed``
    Until ``until`` (at most 24 hours), confirmed with the device's own
    authentication (``auth: "device"``).

Arbitration
===========

The Inbox sends a request to every device in the group that declared
``ask`` and can hold all of its options. The first valid answer that reaches
the Inbox decides the request; the clocks of the devices play no part. The
Inbox acknowledges that answer with ``accepted: true`` and refuses later
answers with ``accepted: false`` and the reason ``closed``. It then sends
``close`` to the other devices that hold the request, with the device that
answered and its choice.

An answer is refused when:

* it comes from a registrar, which never decides a request (``not_owner``);
* the request is already decided (``closed``) or has expired (``expired``);
* the choice is not an option (``bad_choice``);
* it allows above the device's highest risk, or allows a high-risk request
  without a press and hold (``needs_hold``);
* its scope is not allowed for the request or the device
  (``scope_not_allowed``).

Expiry
======

Every request expires. The default life is 5 minutes for a request from an
interactive session and 30 minutes for a headless one (``ask_ttl_s`` and
``headless_ttl_s`` in ``config.json``); no request lives longer than 24
hours. **An expired request is denied.** The Inbox sends ``close`` with the
reason ``expired`` to the devices that hold it.

No device can answer
====================

When no device in the group can answer a request, the Inbox refuses it with
``no_surface`` at once instead of letting it expire. The agent decides what
to do; the Claude Code hook leaves the decision to Claude Code's own prompt.

Notices about requests
======================

A device without ``ask``, or one that cannot hold the options of a request,
receives an urgent notice that a decision is wanted on another device.
