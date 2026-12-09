=============
Release notes
=============

0.1.0 (unreleased)
==================

First version.

* Contract 1.0: ``message.send/1`` with the kinds text, notice, voice,
  quick, task, answer, ask, status, result, close and read; ``inbox.pair/1``.
* The device group, pairing with a one-time code, per-device limits and
  features.
* Requests with risk levels, scopes, first-answer arbitration and expiry as
  denial.
* Tasks from devices to agents, with progress and results.
* A persistent delivery queue with retries; devices are served at the same
  time, cards and phones before computers.
* Claude Code hooks, an MCP server, a command line and a local HTTP API.
* The scheduler: Claude Code, or another program, started for each task.
* ``inbox.query/1`` for owner devices.
* Several computers: a desktop that belongs to another Inbox, the panel and
  its local API.
* Read marks passed on to the owner's other devices; voice messages without a
  transcript are refused with ``no_transcript``.
* Plain-text results and notices for cards.
* ``install --service`` (LaunchAgent, systemd user unit) and declarations
  through ``service.d`` on a Mac with ANet Local.
