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

Forms
=====

A request of contract 1.1 may name a form (``form`` in ``POST /v1/ask``).
The Inbox fills in what the form leaves out, checks the request, and sends
each device the form it can show (:ref:`shaping`).

``confirm``
    An approval with *Confirm* and *Cancel*.

``plan``
    An approval of a plan with *Approve plan* and *Keep planning*, at least
    medium risk.

``question``
    Suggested answers in ``options`` and, with ``free`` greater than 0, an
    answer in free text of at most ``free`` bytes. The Inbox adds *Skip*,
    which declines. A card shows the suggestions as a choice.

``multi``
    Several of ``options``, between ``multi.min`` and ``multi.max`` (by
    default one to all). The Inbox adds *Skip*. A device without the feature
    ``multi`` answers one option.

``questions``
    One to four questions in ``questions``, answered together. A single
    question becomes the form ``question`` (or ``multi``), which every
    device can show; two or more need a device with the feature
    ``question``, and the others receive a notice that an answer is wanted
    on another device.

``elicitation``
    Information an agent's tool asks for, answered in free text; the Inbox
    adds *Decline*.

The outcome of a question-like request (``question``, ``multi``,
``questions``, ``elicitation``) carries ``values``: per question, the labels
chosen or the free text, whichever device answered.

Risk
====

Every request carries a risk: 0 low, 1 medium, 2 high. A request whose
``kind`` is ``p0raw`` (raw private content would leave the owner) is high
risk whatever its stated risk.

Each device kind has a highest risk it may approve (:doc:`devices`). A card
may deny any request but approve at most medium risk, because it cannot tell
who holds it. A phone or desktop approves a high-risk request only with a
press and hold (``hold``) and only for this once.

An answer given away from the application itself (``via``
``notification``, ``widget``, ``watch``, ``live-activity``,
``remote-control``, or a surface the contract does not name) may allow at
most medium risk, and only for this once. Declining is possible from any
surface.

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

Grants
======

An answer that allows with the scope ``task`` or ``timed`` records a grant.
While it is in force, a later approval of the same category, up to the same
risk, is allowed at once without asking: for the same task until the task
ends (scope ``task``), or for the same thread until the time set (scope
``timed``). Grants never cover high risk, raw private content, or forms
other than plain approvals and confirmations. The outcome of a request
allowed by a grant names it in ``grant``.

.. code-block:: sh

   anet-inbox grants            # the grants in force
   anet-inbox grants revoke ID  # end one now

Every grant, its use and its revocation are recorded in the audit trail.

Arbitration
===========

The Inbox sends a request to the devices that the routing policy names
(:doc:`routing`) and that declared ``ask`` and can hold all of its options. The first valid answer that reaches
the Inbox decides the request; the clocks of the devices play no part. The
Inbox acknowledges that answer with ``accepted: true`` and refuses later
answers with ``accepted: false`` and the reason ``closed``. It then sends
``close`` to the other devices that hold the request, with the device that
answered and its choice.

An answer is refused when:

* it comes from a registrar, which never decides a request (``not_owner``);
* the request is already decided (``closed``) or has expired (``expired``);
* the choice is not an option, or the answer chooses nothing where the
  request takes no free text (``bad_choice``);
* its options or values are not offered by the request, are too many or
  too few, or name the option that declines with others (``bad_values``);
* it gives no free text where only free text answers (``text_required``),
  or more than the request allows (``text_too_long``);
* it allows above medium risk from a surface away from the application
  (``remote_surface``);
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
``no_surface`` at once instead of letting it expire. This includes devices
the routing policy switches off for the agent, and devices whose quiet
hours hold the request beyond its expiry. When the policy routes the
request only while the owner is away and the owner is at this computer, it
is refused with ``owner_present``. The agent decides what
to do; the Claude Code hook leaves the decision to Claude Code's own prompt.

Notices about requests
======================

A device without ``ask``, or one that cannot hold the options of a request,
receives an urgent notice that a decision is wanted on another device.

Masking
=======

Before a request is stored or sent, the Inbox masks secrets in its text,
reason, details, preview and options (:ref:`redaction`).
