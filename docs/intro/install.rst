============
Installation
============

Requirements
============

* Linux or macOS.
* An anet node, version 0.3.9 or later, initialised and running
  (``anet init``, ``anet up``).
* Go 1.26 or later to build from source.

Building
========

.. code-block:: sh

   git clone https://github.com/ANetResearch/ANet-Inbox.git
   cd ANet-Inbox
   go build -o anet-inbox ./cmd/anet-inbox
   install -m 0755 anet-inbox ~/.local/bin/

Declaring the capabilities on the node
======================================

``anet-inbox install`` writes the Inbox's capabilities into the node's
``config.json`` and restarts the node once:

.. code-block:: sh

   anet-inbox install --name "Workstation" --lang en

The command describes the change and asks for confirmation; ``--yes`` skips
the question. It changes only the entries it owns, keeps the original
configuration as ``config.json.anetinbox-backup`` (written once) and the
configuration before each change as ``config.json.anetinbox-prev``, and
restores the latter when the node does not start with the new one.

The node's data directory is taken from ``ANET_DATA_DIR`` or ``ANET_HOME``,
and is ``~/.anet`` otherwise.

.. note::

   On a Mac with ANet Local, ANet Local is the only program that writes the
   node's configuration. ``anet-inbox install`` detects it and writes its
   declarations to ``~/.anet-inbox/service.d/inbox.json`` instead. ANet Local
   checks that the file belongs to the user, accepts only entries whose
   backend and token are in the Inbox's ``run`` directory, merges them into
   ``config.json`` within a few seconds and restarts the node. The other
   sections of ``config.json`` are kept unchanged.

Running
=======

.. code-block:: sh

   anet-inbox serve

The server must keep running. ``anet-inbox install --service`` (the default
on macOS) starts it at login: a LaunchAgent on macOS, started at once; on
Linux a systemd user unit, which ``systemctl --user enable --now anet-inbox``
enables. The server reads the node's files for each call and does not need to
be restarted when the node restarts.

Checking
========

.. code-block:: sh

   anet-inbox status

The status lists the node, the paired devices, the pending requests and the
delivery queue.

Removing
========

.. code-block:: sh

   anet-inbox uninstall

The command stops the LaunchAgent, removes the Inbox's capabilities from the
node's configuration (on a Mac with ANet Local, it removes the declaration
file and ANet Local withdraws the entries) and restarts the node. The Inbox
directory (``~/.anet-inbox``) is kept.
