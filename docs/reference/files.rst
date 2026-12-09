=====
Files
=====

The Inbox directory is ``~/.anet-inbox``, or ``ANET_INBOX_DIR``. Its path
must not contain spaces, because the anet daemon reads socket paths from
URLs.

``config.json``
    ``name`` (shown to devices), ``lang`` (``en`` or ``zh``, the language of
    texts the Inbox writes), ``anet_data_dir``, ``agent``, ``thread``,
    ``ask_ttl_s`` (default 300), ``headless_ttl_s`` (default 1800).

``inbox.db``
    The database (SQLite): devices, messages, requests, tasks, the delivery
    queue, pairing windows and the audit log.

``files/``
    Audio of voice instructions, ``<id>.ul``.

``run/inbox.sock``
    The local API (:doc:`local-api`).

``run/svc.sock`` and ``run/svc.token``
    The service socket on which the anet daemon delivers calls to the Inbox,
    and the token the daemon presents.

``run/turns/``
    Start times of Claude Code turns, for the ``Stop`` hook.

In the anet node's data directory, ``anet-inbox install`` changes
``config.json`` and keeps ``config.json.anetinbox-backup`` and
``config.json.anetinbox-prev``.
