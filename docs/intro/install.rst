============
Installation
============

Requirements
============

* Linux or macOS.
* An anet node, version 0.3.9 or later, initialised and running
  (``anet init``, ``anet up``).
* Go 1.26 or later to build from source.

Installing a release
====================

Each release offers the binaries ``anet-inbox-linux-amd64``,
``anet-inbox-linux-arm64`` and ``anet-inbox-darwin-arm64``, the script
``install.sh`` and ``SHA256SUMS``, the SHA-256 of each of them. The script
installs the binary for the current user without ``sudo``. It is meant to be
downloaded, checked, read and run, not piped into a shell:

.. code-block:: sh

   curl -fLO https://github.com/ANetResearch/ANet-Inbox/releases/download/v0.3.2/install.sh
   curl -fLO https://github.com/ANetResearch/ANet-Inbox/releases/download/v0.3.2/SHA256SUMS
   sha256sum --check --ignore-missing SHA256SUMS      # on macOS: grep ' install.sh$' SHA256SUMS | shasum -a 256 -c
   less install.sh
   sh install.sh

The script first prints what it will do and asks for confirmation; with
``--yes`` it proceeds without asking, and without a terminal to ask on it
stops unless ``--yes`` is given. It then:

1. downloads ``SHA256SUMS`` and the binary for this system (for example
   ``anet-inbox-linux-amd64``) of the same release, from
   ``https://github.com/ANetResearch/ANet-Inbox/releases/download/v<version>/``,
   with ``curl`` or ``wget``, over HTTPS only (redirects included). These
   two requests are the only network access;
2. checks that the binary's SHA-256 is the one that ``SHA256SUMS`` gives
   for it, on exactly one line, and stops without installing anything if
   it is not;
3. installs the binary as ``~/.local/bin/anet-inbox`` (mode 0755),
   replacing an earlier one;
4. on Linux, writes the systemd user unit
   ``~/.config/systemd/user/anet-inbox.service`` (mode 0644), the same unit
   as ``anet-inbox install --service`` writes. A different unit already
   there is kept as ``anet-inbox.service.prev``. The unit is neither
   enabled nor started.

It writes nothing else outside a temporary directory, which it removes;
runs nothing it downloads; refuses to run as ``root``; and does not change
the anet node, Claude Code or any other program. It ends by printing the
next steps (``anet-inbox install``, enabling the unit, ``hooks install``,
``mcp install``, ``pair``).

``--version V``
    Installs release ``V`` instead of the script's own.

``--prefix DIR``
    Installs the binary as ``DIR/bin/anet-inbox`` (an absolute path).

``--no-service``
    Writes no unit. No unit is written on macOS, where ``anet-inbox install
    --service`` writes a LaunchAgent, nor when a path would need quoting in
    a unit.

``--base-url URL``
    Downloads the two files from ``URL`` (``https://``), or copies them
    from a local directory (``file:///path``), for example a mirror or a
    verified copy.

The environment variables ``ANET_INBOX_DIR`` (the Inbox directory named in
the unit) and ``XDG_CONFIG_HOME`` (where the unit is written) are honoured.

The npm package
---------------

The npm package ``anet-inbox-install`` carries the same ``install.sh`` and
nothing else: it has no dependencies and no install scripts, so installing
it runs nothing and downloads nothing. Its one command runs the script with
the arguments given:

.. code-block:: sh

   npx anet-inbox-install            # the same plan, question and checks
   npx anet-inbox-install --yes

Building
========

.. code-block:: sh

   git clone https://github.com/ANetResearch/ANet-Inbox.git
   cd ANet-Inbox
   go build -o anet-inbox ./cmd/anet-inbox
   install -m 0755 anet-inbox ~/.local/bin/

``make build`` does the same into ``bin/``, ``make check`` runs the vet
checks, the tests and the race detector, and ``make dist VERSION=0.3.2``
builds the three release binaries with ``SHA256SUMS`` into ``dist/``;
``make npm`` packs the npm package there. The release workflow runs these
for a version tag and attaches the files to a draft release, which a
maintainer reviews and publishes.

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
Linux a systemd user unit (the one ``install.sh`` writes), which
``systemctl --user daemon-reload && systemctl --user enable --now
anet-inbox`` enables; ``loginctl enable-linger`` keeps it running without a
login session. The server reads the node's files for each call and does not need to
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
