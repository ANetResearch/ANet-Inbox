=========
Local API
=========

The Inbox serves HTTP with JSON bodies on the Unix socket
``~/.anet-inbox/run/inbox.sock``. The socket is readable and writable by its
owner only; there is no other authentication. Errors are answered with
status 422 and ``{"error": "<code>", "message": "<text>"}``.

Parameters named ``wait`` are seconds to wait for a change before the
answer.

.. list-table::
   :header-rows: 1
   :widths: 36 64

   * - Endpoint
     - Purpose
   * - ``GET /v1/status``
     - Node, devices, pending requests, delivery queue.
   * - ``POST /v1/notify``
     - Sends a notice: ``text``, ``title``, ``thread``, ``agent``, ``pri``,
       ``kind`` (``notice`` or ``text``).
   * - ``POST /v1/ask?wait=S``
     - Creates a request (fields as in :doc:`../topics/requests`: ``text``,
       ``risk``, ``category``, ``options``, ``deny``, ``scopes``, ``ttl_s``,
       ``reason``, ``detail``, ``thread``, ``agent``, ``task_id``) and waits
       up to ``wait`` seconds for the outcome.
   * - ``GET /v1/ask?id=ID&wait=S``
     - Reads a request and its outcome.
   * - ``POST /v1/ask/cancel``
     - Withdraws a request: ``{"id": ...}``.
   * - ``GET /v1/tasks/next?wait=S&thread=T``
     - Takes the next task.
   * - ``GET /v1/tasks/input?id=ID``
     - Follow-up messages of a task.
   * - ``POST /v1/tasks/progress``
     - Progress of a task.
   * - ``POST /v1/tasks/finish``
     - Finishes a task.
   * - ``GET /v1/messages?thread=T&after=SEQ&limit=N&wait=S``
     - Messages, oldest first.
   * - ``GET /v1/devices``, ``POST /v1/devices``,
       ``POST /v1/devices/remove``
     - The device group.
   * - ``POST /v1/pair``
     - Opens a pairing window: ``{"minutes": N}``.
   * - ``GET /v1/panel?since=SEQ&wait=S``
     - The panel (:doc:`../topics/members`): ``seq``, ``name``, ``asks``,
       ``recent``, ``inboxes``. Returns when ``seq`` passes ``since``, or
       after ``wait`` seconds (at most 60).
   * - ``POST /v1/panel/answer``
     - Answers a request of this Inbox (``inbox`` empty) or of an upstream:
       ``{"id", "inbox", "choice", "hold"}``. Returns the acknowledgement.
   * - ``POST /v1/panel/send``
     - Sends an instruction: ``{"inbox", "text"}``.
   * - ``GET /v1/upstreams``, ``POST /v1/upstreams``,
       ``POST /v1/upstreams/remove``
     - The Inboxes this Inbox belongs to as a desktop device:
       ``{"aid", "name"}``.

The outcome of a request has ``state`` (``waiting``, ``allowed``,
``denied``, ``chosen``, ``expired``, ``cancelled``), and for a decided
request ``choice``, ``option``, ``scope`` and ``by``.
