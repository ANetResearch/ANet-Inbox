=================
Several computers
=================

An owner may run an Inbox on several computers, for example on a Linux
server where the agents work and on a Mac. The Mac's Inbox can then join the
server's device group as a *desktop* device: the server's requests, notices
and results reach the Mac as they reach the cards, the server's tasks are
mirrored on the Mac with their conversations, and the owner answers, writes
to a task or gives the server a new task from whichever device is at hand.
The first valid answer decides.

The Inbox whose group a computer joined is its *upstream*. A computer may
have several upstreams; each is either another computer of the owner's or,
through a collaborator grant (:doc:`collaborators`), another person's
Inbox.

Joining
=======

On the second computer, with the pairing text that ``anet-inbox pair``
shows on the server:

.. code-block:: sh

   anet-inbox upstreams join 'anet-inbox:1;aid=...;code=...;name=Server;exp=...'

The command (``POST /v1/upstreams/join``) puts the server's node on this
node's allow list, calls the server's ``inbox.pair/1`` with the proof of the
code (the code itself never travels), naming this computer as a desktop of
contract 1.2 with the features ``ask``, ``result``, ``status``, ``task``,
``question`` and ``multi``, and records the server as an upstream. From then
on the server calls this computer's ``message.send/1`` with its messages.

On a Mac with ANet Local, pasting the server's pairing text into ANet Local
(*Contacts*, *Add agent*) registers the cards and the Mac as a desktop of
contract 1.0, then records the upstream (``POST /v1/upstreams``) and edits
the allow list itself. ``anet-inbox upstreams hello AID`` (``POST
/v1/upstreams/{aid}/hello``) then declares the Mac's Inbox to the server as
a desktop of contract 1.2 with the features above, so that the forms and
task objects of 1.1 reach it. A body ``{"features": ["session",
"transcript", "resume"]}`` adds the features of 1.2, with which the owner's
application on the Mac reads the server's sessions and transcripts through
the query proxy and resumes its sessions (:doc:`../reference/local-api`);
they are kept for later declarations.

Elsewhere, the same takes two steps: on the server,
``anet-inbox devices add AID --kind desktop --features ask,result,status``
with the AID of the second computer's node; on the second computer,
``anet-inbox upstreams add AID --name Server``.

``anet-inbox upstreams remove AID`` leaves an upstream: its mirror is
deleted, what still waits to be sent to it is withdrawn, and its node
leaves the allow list when this Inbox put it there and nothing else of the
Inbox needs it. The server keeps the computer in its group until the owner
removes it there.

The mirror
==========

The member keeps the upstream's messages apart from its own (table
``remote``) and keeps one entry per upstream task (table ``remote_task``):

* A request waits until it is answered, closed by the upstream or expired.
  A ``close`` from the upstream marks it as decided and records who decided
  it.
* A ``status``, ``text``, ``result`` or request about a task updates the
  task's entry: thread, title, application, agent, state, latest progress,
  result. The task's conversation is the upstream's requests, texts (the
  agent's, and the owner's from any device that has the feature ``task``),
  results and latest status, with what this computer sent about the task,
  oldest first.
* Each message sent from this computer is recorded with its outcome:
  ``sent``, then ``delivered``, ``refused`` (with the upstream's reason) or
  ``failed``. An answer is ``answering`` until the upstream acknowledges it,
  then ``answered``, ``closed`` (another device decided first), ``expired``
  or ``refused``; when it could not be delivered, the request is open again
  and may be answered once more.

The mirror holds only what the upstream sent while this computer was a
member. To fill it, ``anet-inbox upstreams tasks AID --refresh`` reads the
upstream's task list, and ``anet-inbox upstreams task AID ID --refresh``
one task with its messages and open requests, both through the query proxy
below. A request the upstream no longer lists as open is then marked
closed. The mirror is pruned with the other content, as the routing
policy's retention says.

The owner's actions
===================

From the panel, ANet One or the command line, the owner may:

* answer an upstream's request with any form of contract 1.1 (``POST
  /v1/panel/answer`` with ``inbox``): the answer is checked against the
  request's form here, sent through the delivery queue, and arbitrated
  again by the upstream, whose acknowledgement says whether it decided the
  request;
* write to a task (``POST /v1/upstreams/{aid}/tasks/{id}/message``): the
  upstream gives the text to the task's agent, or starts a follow-up task
  when the task has ended and its policy allows it;
* cancel a task (``POST /v1/upstreams/{aid}/tasks/{id}/cancel``);
* give the upstream a new task (``POST /v1/upstreams/{aid}/tasks``), for
  the agents of a thread, or for its default thread;
* with an upstream of contract 1.3, read its projects and start a task in
  one of them (``POST /v1/computers/projects`` and ``POST
  /v1/computers/tasks``; :ref:`run-on`).

Each of these is a ``message.send/1`` call to the upstream through the
delivery queue; its outcome is recorded in the mirror as above. A task
started in a project is sent at once and answered with the upstream's
decision; it goes through the delivery queue only when the upstream does
not answer in time.

The query proxy
===============

An upstream is not an owner device of the member: it cannot submit tasks or
queries to it. The member, being a device of the upstream's group, may
query the upstream: ``POST /v1/upstreams/{aid}/query`` passes an
``inbox.query/1`` call through the member's node and returns the upstream's
answer, within 20 seconds. The proxy passes the operations that read:
``tasks``, ``task``, ``pending``, ``agents``, ``messages``, ``get`` and
``devices``. Any other operation, ``hello`` and ``sync`` included, is
refused with ``bad_op``: the member makes those calls for its own
membership. The upstream's refusal is returned as ``refused`` with its
reason; an unknown upstream is refused with ``unknown_request``.

A member registered as a desktop of contract 1.0 receives from the
upstream exactly what contract 1.0 defines; the fields of 1.1 reach it only
after it declares 1.1 with ``hello``.

Another person's Inbox
======================

An upstream added with ``--peer`` (``"peer": true``) belongs to another
person, who gave this computer's node a collaborator grant
(:doc:`collaborators`). It is mirrored in the same way, but that Inbox
decides what reaches this computer and what this computer may do: it sends
only the threads, and answers only the queries, that its grant covers, and
refuses the rest with ``not_owner``. An answer to it that allows high
risk, or for longer than once, is refused here already. When its grant
ends, its refusals of this computer's answers mark the requests
``refused`` in the mirror.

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
for an answer relayed from a phone, which may allow at most medium risk.
``POST /v1/panel/send`` sends a one-line instruction to this Inbox or to an
upstream.

ANet Local shows the panel in its menu bar and uses the change signal to wake
the cards on the local network, so that they fetch the request from the hub
at once instead of at their next scheduled poll. The wake signal carries no
content.
