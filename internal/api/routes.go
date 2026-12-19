package api

import "github.com/mikolajmikolajczyk/tapeshelf/internal/access"

// table has every endpoint, in the order of docs/api.md.
func (a *API) table() []route {
	return []route{
		{on: "GET /api/v1/storage/mounts", scope: access.Read, do: a.listMounts},
		{on: "POST /api/v1/storage/mounts/check", scope: access.Admin, do: a.checkMounts},
		{on: "GET /api/v1/storage/tree", scope: access.Read, do: a.storageTree},
		{on: "POST /api/v1/drives/{id}/test", scope: access.Admin, do: a.testDrive},

		{on: "GET /api/v1/jobs", scope: access.Read, do: a.listJobs},
		{on: "GET /api/v1/jobs/{id}", scope: access.Read, do: a.getJob},
		{on: "GET /api/v1/jobs/{id}/log", scope: access.Read, do: a.getJobLog},
		{on: "POST /api/v1/jobs", scope: access.Queue, do: a.createJob},
		{on: "POST /api/v1/jobs/{id}/pause", scope: access.Queue, do: a.pauseJob},
		{on: "POST /api/v1/jobs/{id}/resume", scope: access.Queue, do: a.resumeJob},
		{on: "POST /api/v1/jobs/{id}/cancel", scope: access.Queue, do: a.cancelJob},
		{on: "DELETE /api/v1/jobs/{id}", scope: access.Queue, do: a.removeJob},
		{on: "POST /api/v1/jobs/{id}/move", scope: access.Queue, do: a.moveJob},
		{on: "POST /api/v1/jobs/{id}/run-now", scope: access.Queue, do: a.runJobNow},
		{on: "POST /api/v1/jobs/{id}/skip", scope: access.Queue, do: a.skipJob},
		{on: "POST /api/v1/jobs/{id}/snooze", scope: access.Queue, do: a.snoozeJob},

		{on: "GET /api/v1/drives", scope: access.Read, do: a.listDrives},
		{on: "GET /api/v1/drives/{id}", scope: access.Read, do: a.getDrive},
		{on: "POST /api/v1/drives/{id}/eject", scope: access.Queue, do: a.ejectDrive},

		{on: "GET /api/v1/settings", scope: access.Read, do: a.getSettings},
		{on: "PATCH /api/v1/settings", scope: access.Admin, do: a.changeSettings},
		{on: "POST /api/v1/settings/notifications/test", scope: access.Admin, do: a.testNotification},
		{on: "GET /api/v1/tokens", scope: access.Admin, do: a.listTokens},
		{on: "POST /api/v1/tokens", scope: access.Admin, do: a.createToken},
		{on: "DELETE /api/v1/tokens/{id}", scope: access.Admin, do: a.revokeToken},
		{on: "GET /api/v1/me", scope: access.Read, do: a.me},
		{on: "GET /api/v1/events", scope: access.Read, stream: a.events},
		{on: "GET /healthz", scope: access.None, do: a.healthz},
		{on: "GET /api/v1/version", scope: access.Read, do: a.version},
		{on: "GET /api/v1/openapi.yaml", scope: access.Read, do: a.openAPI},
	}
}
