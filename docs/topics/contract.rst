============
Contract 1.0
============

The contract is the set of capability calls that ANet Card, ANetHi, the
desktop applications and every ANet Inbox exchange through their anet nodes.
It is versioned as a whole; this page describes version 1.0. The Go package
``github.com/ANetResearch/ANet-Inbox/contract`` implements it, the JSON
Schema ``contract/schema/message.schema.json`` describes the message object,
and the test vectors in ``contract/vectors`` fix the behaviour for other
implementations.

Capabilities
============

``message.send/1``
    Carries every message, in both directions. Cards, phones, desktops and
    Inbox nodes provide it.

``inbox.pair/1``
    Adds devices to the owner's device group of an Inbox. Public only while a
    pairing window is open.

``inbox.query/1``
    Lets owner devices read the agents, pending requests and tasks, messages
    and devices of an Inbox (:ref:`query`). Offered to the peers on the
    node's allow list; the Inbox answers only devices of its group, and not
    registrars.

A request and its answer are two separate ``message.send/1`` calls. The anet
daemon does not forward follow-up messages inside a task to the provider of a
capability, so the contract never relies on them.

Calls
=====

The arguments of ``message.send/1`` are one JSON object, the *message*. A
voice message attaches its audio as the call's file ``<id>.ul``. The provider
answers with one JSON object, the *acknowledgement*, which the daemon returns
to the caller as the result of the call:

.. code-block:: json

   {"id": "n-xa7trslj3rfakzlx", "state": "delivered"}

A provider that cannot accept a call answers with an error code instead
(HTTP 4xx with ``{"error": "<code>"}``): ``bad_id``, ``bad_kind``, ``bad_text``,
``bad_ask``, ``bad_answer`` and the other codes of :ref:`validation`, or
``not_owner`` when a caller outside the device group sends a kind reserved to
it.

Receivers ignore fields they do not know, and treat an unknown kind as
``text``.

Message
=======

.. list-table::
   :header-rows: 1
   :widths: 14 10 76

   * - Field
     - Type
     - Meaning
   * - ``id``
     - string
     - Unique per sender: 1–23 characters of ``[A-Za-z0-9._:-]``. A repeated
       id is acknowledged again and not processed twice.
   * - ``kind``
     - string
     - One of the kinds below.
   * - ``at``
     - integer
     - Sending time, Unix seconds.
   * - ``text``
     - string
     - UTF-8, at most 4000 characters; devices store less (see
       :doc:`devices`).
   * - ``reply_to``
     - string
     - The id of the message this one refers to.
   * - ``thread``
     - string
     - Conversation within the Inbox, 1–32 characters of
       ``[A-Za-z0-9._:-]``. Default ``agent``.
   * - ``agent``
     - string
     - Display name of the agent, at most 32 bytes.
   * - ``pri``
     - integer
     - 0 silent (stored only), 1 normal (default), 2 urgent (wakes the
       device and vibrates).
   * - ``title``
     - string
     - Short title. Devices without details fold it into the text.
   * - ``voice``
     - object
     - ``{"fmt": "mulaw", "rate": 16000, "ms": <length>}`` for kind
       ``voice``.
   * - ``task``, ``status``, ``result``, ``ask``, ``answer``, ``close``,
       ``read``
     - object
     - The object of the kind of the same name.

Kinds
=====

``text``
    A message. Always understood.

``notice``
    A message from an agent or a system that needs no reply. Always
    understood.

``voice``
    A voice message: µ-law, 16 kHz, mono, attached as ``<id>.ul``; ``text``
    holds its transcript when there is one. A device sends a voice message
    to an Inbox as its transcript, without the audio: anet 0.3.9 accepts a
    capability's files only in the exact number its file rule sets, and the
    Inbox's ``message.send/1`` has no file rule so that calls without files
    are accepted. A voice message without a transcript does not start a
    task: the acknowledgement has ``task`` set to ``refused`` and ``reason``
    to ``no_transcript``, and the sender receives a notice that asks for the
    instruction in writing.

``quick``
    One of the device's quick replies.

``task``
    An instruction from an owner device to the agents of an Inbox. Optional
    object ``task``: ``trust`` (0–3), ``due`` (Unix seconds), ``ctx``
    (context references), and ``op: "cancel"`` with ``reply_to`` to cancel a
    task.

``ask``
    A request for a decision; see :doc:`requests`. Object ``ask``:

    .. list-table::
       :widths: 14 86

       * - ``type``
         - ``approval``, ``choice`` or ``context``.
       * - ``risk``
         - 0 low, 1 medium, 2 high.
       * - ``kind``
         - ``p0raw`` when raw private content would leave the owner; treated
           as high risk.
       * - ``category``
         - ``read``, ``exec``, ``write``, ``delete``, ``send``, ``calendar``,
           ``files``, ``pay`` or ``other``.
       * - ``expires``
         - Unix seconds. At most 24 hours after ``at``.
       * - ``options``
         - 2–8 non-empty strings. Option 0 of an approval allows.
       * - ``deny``
         - Index of the option that denies. Required; for an approval it is
           not 0.
       * - ``scopes``
         - Scopes an allowing answer may take: ``once``, ``task``,
           ``timed``. High risk allows ``once`` only.
       * - ``reason``, ``detail``, ``preview``
         - Text for devices that show details.

``answer``
    Decides the ask named by ``reply_to``. Object ``answer``: ``choice``
    (required), ``scope`` (default ``once``), ``until`` (for ``timed``),
    ``hold`` (the device confirmed a press and hold), ``auth`` (``none`` or
    ``device`` for Face ID, Touch ID and Windows Hello), ``text``.

    The acknowledgement of an answer carries the arbitration:
    ``accepted`` (boolean), and when it is false, ``reason`` (``closed``,
    ``expired``, ``needs_hold``, ``scope_not_allowed``, ``bad_choice``,
    ``unknown_request``) with ``by`` and ``choice`` of the answer that
    decided the request.

``close``
    Tells a device that an ask it holds is no longer open. ``reply_to`` names
    the ask; object ``close``: ``reason`` (``answered``, ``expired``,
    ``cancelled``, ``superseded``), ``by`` (the device that answered) and
    ``choice``.

``status``
    Progress of the task named by ``reply_to``: ``state`` (``queued``,
    ``running``, ``waiting``, ``done``, ``failed``, ``cancelled``), ``step``,
    ``n``, ``of``.

``result``
    Ends the task named by ``reply_to``: ``state`` (``done``, ``failed``,
    ``cancelled``) and ``more`` (true when the text was shortened for the
    receiving device).

``read``
    Marks the messages of a thread as read up to ``upto``. The Inbox passes
    a read mark on to the owner's other devices that declared ``read``, so
    that a message read on one device is shown as read on the others.

Features
========

``text`` and ``notice`` are always understood. A device declares the other
kinds it handles when it is paired, and an Inbox never sends a device a kind
it did not declare:

``ask``
    Shows asks, answers them and handles ``close``. A device without it
    receives an ask as a notice that names the request.

``result``
    Shows results. A device without it receives a notice that starts with
    the outcome.

``status``
    Shows task progress. A device without it receives none.

``read``, ``context``, ``voice``
    Read marks, context requests (phones), voice attachments from the Inbox.

Results and notices sent to cards are reduced to plain text: code fences,
headings, emphasis and backquotes are removed, list items are joined with
``·``, and lines are joined with spaces.

.. _query:

Queries
=======

The arguments of ``inbox.query/1`` are one JSON object with ``op``:

``{"op": "agents"}``
    One entry per thread with ``thread``, ``name``, ``state`` (``idle``,
    ``working`` while a task is open, ``waiting`` while a request is open)
    and ``last_at``.

``{"op": "pending"}``
    ``asks`` (open requests, highest risk first, then the earliest expiry)
    and ``tasks`` (tasks that have not ended, oldest first).

``{"op": "messages", "thread": T, "before": S, "limit": N}``
    Messages, newest first, received before ``before`` (Unix seconds; 0 for
    the newest), at most 50 and at most 256 KB.

``{"op": "get", "id": ID}``
    One message.

``{"op": "devices"}``
    The device group: ``aid``, ``kind``, ``name``, ``last_seen``.

An unknown ``op`` is refused with ``bad_op``, an unknown message with
``unknown_request``, and a caller outside the device group, or a registrar, with
``not_owner``.

.. _validation:

Validation
==========

An Inbox validates every message before it acts on it and refuses an
invalid one with one of these codes: ``bad_id``, ``bad_kind``, ``bad_at``,
``bad_text``, ``bad_thread``, ``bad_reply_to``, ``bad_agent``, ``bad_pri``,
``bad_voice``, ``bad_task``, ``bad_answer``, ``bad_ask``, ``bad_status``,
``bad_result``, ``bad_close``, ``bad_read``. ``contract/vectors/validate.json``
lists valid and invalid examples with their codes.

Pairing
=======

An Inbox shows a pairing text::

   anet-inbox:1;aid=<Inbox AID>;code=<code>;name=<name>;exp=<Unix seconds>

The code is 10 characters of the base32 alphabet; spaces and dashes are
ignored and letters are case-insensitive. The device calls ``inbox.pair/1``
with:

.. code-block:: json

   {
     "proof": "<base64url HMAC>",
     "devices": [
       {"aid": "<device AID>", "kind": "phone", "name": "iPhone",
        "features": ["ask", "result", "status", "voice"]}
     ]
   }

The proof is HMAC-SHA256, keyed with the normalised code, over
``"anet-inbox-pair/1"``, a zero byte, the device AID, a zero byte and the
Inbox AID, encoded in base64url without padding. The code itself never
travels. ``devices[0]`` is the caller; further entries are devices that the
caller registers on the owner's behalf, such as the cards paired with a Mac.
A caller that only registers others, and has no conversation surface of its
own, declares the kind ``registrar``: it joins the group but receives no
messages.
The Inbox answers with ``{"ok": true, "inbox": {"aid", "name", "features"}}``.
