=====
Files
=====

The Inbox directory is ``~/.anet-inbox``, or ``ANET_INBOX_DIR``. Its path
must not contain spaces, because the anet daemon reads socket paths from
URLs.

``config.json``
    ``name`` (shown to devices), ``lang`` (``en`` or ``zh``, the language of
    texts the Inbox writes), ``anet_data_dir``, ``agent``, ``thread``,
    ``ask_ttl_s`` (default 300), ``headless_ttl_s`` (default 1800),
    ``scheduler`` (:doc:`../topics/scheduler`).

``inbox.db``
    The database (SQLite): devices, messages, requests, tasks, the delivery
    queue, pairing windows, upstreams with their messages and mirrored
    tasks, the routing policy, scope and collaborator grants, the phones'
    wake counters, and the audit log. Its schema carries a version; a
    database written by an earlier version is migrated in place when the
    Inbox opens it, and the earlier version can still open the migrated
    database. Content and the audit log are kept as the routing policy's
    retention says (:doc:`../topics/routing`).

``service.d/inbox.json``
    The Inbox's capability declarations for a program that writes the node's
    configuration on its behalf (ANet Local on a Mac). Written by
    ``anet-inbox install``, removed by ``anet-inbox uninstall``.

``files/``
    Audio of voice instructions, ``<id>.ul``.

``run/inbox.sock``
    The local API (:doc:`local-api`).

``run/svc.sock`` and ``run/svc.token``
    The service socket on which the anet daemon delivers calls to the Inbox,
    and the token the daemon presents.

``run/turns/``
    Start times of Claude Code turns, for the ``Stop`` hook.

``run/scheduler-claude-settings.json``
    The Claude Code settings the scheduler passes when the hook is not
    installed elsewhere.

``inbox.log``
    The server's log when it runs as a LaunchAgent.

Outside the Inbox directory, ``anet-inbox install --service`` writes
``~/Library/LaunchAgents/org.agentnetwork.anet-inbox.plist`` on macOS and
``~/.config/systemd/user/anet-inbox.service`` on Linux. ``install.sh``
(:doc:`../intro/install`) writes ``~/.local/bin/anet-inbox`` and, on Linux,
the same unit, keeping a different earlier one as
``anet-inbox.service.prev``.

In the anet node's data directory, ``anet-inbox install`` changes
``config.json`` and keeps ``config.json.anetinbox-backup`` and
``config.json.anetinbox-prev``.
