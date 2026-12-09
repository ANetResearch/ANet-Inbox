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
* A persistent delivery queue with retries.
* Claude Code hooks, an MCP server, a command line and a local HTTP API.
