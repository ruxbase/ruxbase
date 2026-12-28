package core

import "ganigeorgiev.com/pocketbase/dbx"

// CheckOwnerDataId reports whether there is stored data keyed by the owner id
// (AI agents, AI knowledge, storage objects and uploads).
//
// Such data is identified only by the owner id and remains after the record is
// deleted, so the API doesn't allow choosing such id for a new auth record.
func CheckOwnerDataId(app App, ownerId string) (bool, error) {
	if ownerId == "" {
		return false, nil
	}

	var used bool
	err := app.DB().NewQuery(`
		SELECT EXISTS (SELECT 1 FROM {{_ai_agents}} WHERE [[owner_id]] = {:owner})
			OR EXISTS (SELECT 1 FROM {{_ai_knowledge_chunks}} WHERE [[owner_id]] = {:owner})
			OR EXISTS (SELECT 1 FROM {{_storage_objects}} WHERE [[owner_id]] = {:owner})
			OR EXISTS (SELECT 1 FROM {{_storage_uploads}} WHERE [[owner_id]] = {:owner}) AS [[owner_data]]
	`).Bind(dbx.Params{"owner": ownerId}).Row(&used)

	return used, err
}
