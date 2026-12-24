package core

import (
	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// This file starts tasks from devices in a project (contract 1.3,
// task.op "new"): a device of the owner names the text, optionally a
// project of the query projects and an agent role. The task goes to ANet
// One when it is registered on this computer, otherwise to the Inbox's
// other agents (the scheduler, an MCP client), as a task from a device
// always has. A project this computer does not list is refused: another
// folder is added on the computer itself.

// startTask handles task.op "new" from an owner device.
func (c *Core) startTask(d store.Device, m contract.Message) contract.Ack {
	ack := contract.Ack{ID: m.ID, State: "delivered", Task: "refused"}
	if d.Kind == contract.DeviceRegistrar || d.Kind == contract.DeviceCard {
		ack.Reason = contract.ReasonNotOwner
		return ack
	}
	if reason := c.checkWork(m.Task.Project, m.Task.Role); reason != "" {
		ack.Reason = reason
		return ack
	}
	// The title the device gave (1.3, for a task started from another of
	// the owner's computers), or the text's first line.
	title := contract.Clip(firstLine(c.mask(m.Task.Title)), contract.MaxTitleBytes)
	if title == "" {
		title = contract.Clip(firstLine(c.mask(m.Text)), contract.MaxTitleBytes)
	}
	t := store.Task{ID: m.ID, Thread: m.Thread, From: d.AID, Text: m.Text, Title: title,
		State: "open", Origin: d.Name, Source: "device", Project: m.Task.Project, Role: m.Task.Role}
	if c.oneRegistered() {
		t.Route, t.App = routeOne, contract.AppANetOne
	}
	fresh, err := c.st.PutTask(t)
	if err != nil {
		ack.Reason = "internal"
		return ack
	}
	if fresh {
		c.st.Audit(m.ID, "task_started", map[string]any{"from": d.AID, "project": t.Project, "role": t.Role, "route": t.Route})
		c.logf("task %s from %s in %s: %s", t.ID, d.Name, map[bool]string{true: t.Project, false: "the default folder"}[t.Project != ""], contract.Clip(t.Text, 80))
		c.signalTasks()
	}
	ack.Task, ack.TaskID = "accepted", m.ID
	return ack
}
