package api

import "github.com/mikolajmikolajczyk/tapeshelf/internal/access"

// table has every endpoint, in the order of docs/api.md.
func (a *API) table() []route {
	return []route{
		{on: "GET /api/v1/storage/mounts", scope: access.Read, do: a.listMounts},
		{on: "POST /api/v1/storage/mounts/check", scope: access.Admin, do: a.checkMounts},
		{on: "GET /api/v1/storage/tree", scope: access.Read, do: a.storageTree},
		{on: "GET /api/v1/scan", scope: access.Read, do: a.getScan},
		{on: "POST /api/v1/scan", scope: access.Queue, do: a.startScan},
		{on: "POST /api/v1/scan/cancel", scope: access.Queue, do: a.cancelScan},
		{on: "POST /api/v1/scan/confirm-deleted", scope: access.Manage, do: a.confirmDeleted},
		{on: "GET /api/v1/storage/exclusions", scope: access.Read, do: a.getExclusions},
		{on: "PUT /api/v1/storage/exclusions", scope: access.Manage, do: a.setExclusions},
		{on: "POST /api/v1/drives/{id}/test", scope: access.Admin, do: a.testDrive},

		{on: "GET /api/v1/changes", scope: access.Read, do: a.getChanges},
		{on: "GET /api/v1/changes/files", scope: access.Read, do: a.listChangedFiles},

		{on: "GET /api/v1/collections", scope: access.Read, do: a.listCollections},
		{on: "POST /api/v1/collections", scope: access.Manage, do: a.createCollection},
		{on: "POST /api/v1/collections/preview", scope: access.Read, do: a.previewCollection},
		{on: "GET /api/v1/collections/{id}", scope: access.Read, do: a.getCollection},
		{on: "PATCH /api/v1/collections/{id}", scope: access.Manage, do: a.updateCollection},
		{on: "DELETE /api/v1/collections/{id}", scope: access.Manage, do: a.deleteCollection},
		{on: "POST /api/v1/collections/{id}/folders", scope: access.Manage, do: a.addFolder},
		{on: "DELETE /api/v1/collections/{id}/folders/{fid}", scope: access.Manage, do: a.removeFolder},
		{on: "POST /api/v1/collections/{id}/stop", scope: access.Manage, do: a.stopCollection},
		{on: "GET /api/v1/collections/{id}/volumes", scope: access.Read, do: a.listVolumes},
		{on: "GET /api/v1/collections/{id}/items", scope: access.Read, do: a.listCollectionItems},
		{on: "POST /api/v1/collections/{id}/choice", scope: access.Manage, do: a.chooseItems, dryRun: a.planChoice},

		{on: "GET /api/v1/collections/{id}/tree", scope: access.Read, do: a.collectionTree},
		{on: "GET /api/v1/collections/{id}/files", scope: access.Read, do: a.listFiles},
		{on: "GET /api/v1/tapes/{id}/files", scope: access.Read, do: a.listTapeFiles},
		{on: "GET /api/v1/files/{id}", scope: access.Read, do: a.getFile},
		{on: "GET /api/v1/items/{id}", scope: access.Read, do: a.getItem},
		{on: "GET /api/v1/search", scope: access.Read, do: a.search},

		{on: "GET /api/v1/tapes", scope: access.Read, do: a.listTapes},
		{on: "GET /api/v1/tapes/{id}", scope: access.Read, do: a.getTape},
		{on: "PATCH /api/v1/tapes/{id}", scope: access.Manage, do: a.updateTape},
		{on: "GET /api/v1/tapes/{id}/recovery-plan", scope: access.Read, do: a.recoveryPlan},
		{on: "POST /api/v1/tapes/{id}/lost", scope: access.Manage, do: a.markTape},
		{on: "POST /api/v1/tapes/{id}/found", scope: access.Manage, do: a.findTape},

		{on: "GET /api/v1/places", scope: access.Read, do: a.listPlaces},
		{on: "POST /api/v1/places", scope: access.Manage, do: a.createPlace},
		{on: "PATCH /api/v1/places/{id}", scope: access.Manage, do: a.updatePlace},
		{on: "DELETE /api/v1/places/{id}", scope: access.Manage, do: a.deletePlace},
		{on: "GET /api/v1/trips", scope: access.Read, do: a.listTrips},
		{on: "GET /api/v1/trips/next", scope: access.Read, do: a.nextTrip},
		{on: "PATCH /api/v1/trips/{id}", scope: access.Manage, do: a.updateTrip},
		{on: "POST /api/v1/trips/{id}/pack", scope: access.Manage, do: a.packTrip},
		{on: "POST /api/v1/trips/{id}/arrive", scope: access.Manage, do: a.arriveTrip},
		{on: "POST /api/v1/tapes/{id}/arrive", scope: access.Manage, do: a.arriveTape},

		{on: "GET /api/v1/labels/layouts/{kind}", scope: access.Read, do: a.getLabelLayout},
		{on: "PUT /api/v1/labels/layouts/{kind}", scope: access.Manage, do: a.setLabelLayout},
		{on: "POST /api/v1/labels/sheet", scope: access.Read, do: a.labelSheets},
		{on: "POST /api/v1/labels/pdf", scope: access.Manage, do: a.labelPDF},
		{on: "POST /api/v1/labels/test-print", scope: access.Read, do: a.labelTestPrint},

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

		{on: "GET /api/v1/catalog", scope: access.Read, do: a.getCatalog},
		{on: "POST /api/v1/catalog/backup", scope: access.Admin, do: a.backUpCatalog},

		{on: "GET /api/v1/settings", scope: access.Read, do: a.getSettings},
		{on: "PATCH /api/v1/settings", scope: access.Admin, do: a.changeSettings},
		{on: "POST /api/v1/settings/notifications/test", scope: access.Admin, do: a.testNotification},
		{on: "GET /api/v1/tokens", scope: access.Admin, do: a.listTokens},
		{on: "POST /api/v1/tokens", scope: access.Admin, do: a.createToken},
		{on: "DELETE /api/v1/tokens/{id}", scope: access.Admin, do: a.revokeToken},
		{on: "GET /api/v1/me", scope: access.Read, do: a.me},
		{on: "GET /api/v1/exposure", scope: access.Read, do: a.exposure},
		{on: "GET /api/v1/events", scope: access.Read, stream: a.events},
		{on: "GET /healthz", scope: access.None, do: a.healthz},
		{on: "GET /api/v1/version", scope: access.Read, do: a.version},
		{on: "GET /api/v1/openapi.yaml", scope: access.Read, do: a.openAPI},
	}
}
