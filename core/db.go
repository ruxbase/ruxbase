package core

import (
	"errors"
	"fmt"
	"hash/crc32"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	validation "ganigeorgiev.com/pocketbase/ozzo-validation/v4"
	"github.com/AbdullahZaher/ruxbase/tools/security"
	"github.com/spf13/cast"
)

const (
	idColumn string = "id"

	// DefaultIdLength is the default length of the generated model id.
	DefaultIdLength int = 15

	// DefaultIdAlphabet is the default characters set used for generating the model id.
	DefaultIdAlphabet string = "abcdefghijklmnopqrstuvwxyz0123456789"
)

// DefaultIdRegex specifies the default regex pattern for an id value.
var DefaultIdRegex = regexp.MustCompile(`^\w+$`)

// DBExporter defines an interface for custom DB data export.
// Usually used as part of [App.Save].
type DBExporter interface {
	// DBExport returns a key-value map with the data to be used when saving the struct in the database.
	DBExport(app App) (map[string]any, error)
}

// PreValidator defines an optional model interface for registering a
// function that will run BEFORE firing the validation hooks (see [App.Validate]).
type PreValidator interface {
	// PreValidate defines a function that runs BEFORE the validation hooks.
	PreValidate(app App) error
}

// PostValidator defines an optional model interface for registering a
// function that will run AFTER executing the validation hooks (see [App.Validate]).
type PostValidator interface {
	// PostValidate defines a function that runs AFTER the successful
	// execution of the validation hooks.
	PostValidate(app App) error
}

// GenerateDefaultRandomId generates a default random id string
// (note: the generated random string is not intended for security purposes).
func GenerateDefaultRandomId() string {
	return security.PseudorandomStringWithAlphabet(DefaultIdLength, DefaultIdAlphabet)
}

// crc32Checksum generates a stringified crc32 checksum from the provided plain string.
func crc32Checksum(str string) string {
	return strconv.FormatInt(int64(crc32.ChecksumIEEE([]byte(str))), 10)
}

// ModelQuery creates a new preconfigured select data.db query with preset
// SELECT, FROM and other common fields based on the provided model.
func (app *BaseApp) ModelQuery(m Model) *dbx.SelectQuery {
	return app.modelQuery(app.ConcurrentDB(), m)
}

// AuxModelQuery creates a new preconfigured select auxiliary.db query with preset
// SELECT, FROM and other common fields based on the provided model.
func (app *BaseApp) AuxModelQuery(m Model) *dbx.SelectQuery {
	return app.modelQuery(app.AuxConcurrentDB(), m)
}

func (app *BaseApp) modelQuery(db dbx.Builder, m Model) *dbx.SelectQuery {
	tableName := m.TableName()

	return db.
		Select("{{" + tableName + "}}.*").
		From(tableName).
		WithBuildHook(func(query *dbx.Query) {
			query.WithExecHook(execLockRetry(app, defaultMaxLockRetries))
		})
}

// Delete deletes the specified model from the regular app database.
func (app *BaseApp) Delete(model Model) error {
	return app.delete(model, false)
}

// AuxDelete deletes the specified model from the auxiliary database.
func (app *BaseApp) AuxDelete(model Model) error {
	return app.delete(model, true)
}

func (app *BaseApp) delete(model Model, isForAuxDB bool) error {
	event := new(ModelEvent)
	event.App = app
	event.Type = ModelEventTypeDelete
	event.Model = model

	deleteErr := app.OnModelDelete().Trigger(event, func(e *ModelEvent) error {
		pk := cast.ToString(e.Model.LastSavedPK())
		if pk == "" {
			return errors.New("the model can be deleted only if it is existing and has a non-empty primary key")
		}

		// db write
		return e.App.OnModelDeleteExecute().Trigger(event, func(e *ModelEvent) error {
			var db dbx.Builder
			if isForAuxDB {
				db = e.App.AuxNonconcurrentDB()
			} else {
				db = e.App.NonconcurrentDB()
			}

			return baseLockRetry(func(attempt int) error {
				// ruxbase: see record_cascade.go
				if err := lockCascadedRecord(e.App, e.Model); err != nil {
					return err
				}

				_, err := db.Delete(e.Model.TableName(), dbx.HashExp{
					idColumn: pk,
				}).Execute()

				return err
			}, defaultMaxLockRetries)
		})
	})
	if deleteErr != nil {
		errEvent := &ModelErrorEvent{ModelEvent: *event, Error: deleteErr}
		errEvent.App = app // replace with the initial app in case it was changed by the hook
		hookErr := app.OnModelAfterDeleteError().Trigger(errEvent)
		if hookErr != nil {
			return errors.Join(deleteErr, hookErr)
		}

		return deleteErr
	}

	if info := app.completionTx(event, isForAuxDB); info != nil {
		// execute later after the transaction has completed
		info.OnComplete(func(txErr error) error {
			if info.parent != nil {
				event.App = info.parent
			}

			if txErr != nil {
				return app.OnModelAfterDeleteError().Trigger(&ModelErrorEvent{
					ModelEvent: *event,
					Error:      txErr,
				})
			}

			return app.OnModelAfterDeleteSuccess().Trigger(event)
		})
	} else if err := event.App.OnModelAfterDeleteSuccess().Trigger(event); err != nil {
		return err
	}

	return nil
}

// Save validates and saves the specified model into the regular app database.
//
// If you don't want to run validations, use [App.SaveNoValidate()].
func (app *BaseApp) Save(model Model) error {
	return app.save(model, true, false)
}

// SaveNoValidate saves the specified model into the regular app database without performing validations.
//
// If you want to also run validations before persisting, use [App.Save()].
func (app *BaseApp) SaveNoValidate(model Model) error {
	return app.save(model, false, false)
}

// AuxSave validates and saves the specified model into the auxiliary app database.
//
// If you don't want to run validations, use [App.AuxSaveNoValidate()].
func (app *BaseApp) AuxSave(model Model) error {
	return app.save(model, true, true)
}

// AuxSaveNoValidate saves the specified model into the auxiliary app database without performing validations.
//
// If you want to also run validations before persisting, use [App.AuxSave()].
func (app *BaseApp) AuxSaveNoValidate(model Model) error {
	return app.save(model, false, true)
}

// Validate triggers the OnModelValidate hook for the specified model.
func (app *BaseApp) Validate(model Model) error {
	if m, ok := model.(PreValidator); ok {
		if err := m.PreValidate(app); err != nil {
			return err
		}
	}

	event := new(ModelEvent)
	event.App = app
	event.Type = ModelEventTypeValidate
	event.Model = model

	return event.App.OnModelValidate().Trigger(event, func(e *ModelEvent) error {
		if m, ok := e.Model.(PostValidator); ok {
			if err := m.PostValidate(e.App); err != nil {
				return err
			}
		}

		return e.Next()
	})
}

// -------------------------------------------------------------------

func (app *BaseApp) save(model Model, withValidations bool, isForAuxDB bool) error {
	if model.IsNew() {
		return app.create(model, withValidations, isForAuxDB)
	}

	return app.update(model, withValidations, isForAuxDB)
}

func (app *BaseApp) create(model Model, withValidations bool, isForAuxDB bool) error {
	event := new(ModelEvent)
	event.App = app
	event.Type = ModelEventTypeCreate
	event.Model = model

	saveErr := app.OnModelCreate().Trigger(event, func(e *ModelEvent) error {
		// run validations (if any)
		if withValidations {
			validateErr := e.App.Validate(e.Model)
			if validateErr != nil {
				return validateErr
			}
		}

		// db write
		return e.App.OnModelCreateExecute().Trigger(event, func(e *ModelEvent) error {
			var db dbx.Builder
			if isForAuxDB {
				db = e.App.AuxNonconcurrentDB()
			} else {
				db = e.App.NonconcurrentDB()
			}

			var inserted map[string]any // ruxbase: the data of the written row
			dbErr := baseLockRetry(func(attempt int) error {
				if m, ok := e.Model.(DBExporter); ok {
					data, err := m.DBExport(e.App)
					if err != nil {
						return err
					}

					// manually add the id to the data if missing
					if _, ok := data[idColumn]; !ok {
						data[idColumn] = e.Model.PK()
					}

					if cast.ToString(data[idColumn]) == "" {
						return errors.New("empty primary key is not allowed when using the DBExporter interface")
					}

					// ruxbase: see record_references.go
					if record := validatedRecord(e.Model, withValidations, isForAuxDB); record != nil {
						affected, err := app.insertRecordRow(e.App, e.Model.TableName(), record, data)
						if affected > 0 {
							inserted = data
						}
						return err
					}

					result, err := db.Insert(e.Model.TableName(), data).Execute()
					if err != nil {
						return err
					}
					if affected, err := result.RowsAffected(); err == nil && affected > 0 {
						inserted = data
					}

					return nil
				}

				return db.Model(e.Model).Insert()
			}, defaultMaxLockRetries)
			if dbErr != nil {
				return dbErr
			}

			e.Model.MarkAsNotNew()
			// ruxbase: its loaded state is outdated from now on
			if record := recordOfModel(e.Model); record != nil && !isForAuxDB {
				record.markSaved()
				record.detachArm(e.App) // the inserted row is independent of copies
				record.noteStored(e.App, &recordWrite{columns: inserted})
			}

			return nil
		})
	})
	if saveErr != nil {
		event.Model.MarkAsNew() // reset "new" state

		errEvent := &ModelErrorEvent{ModelEvent: *event, Error: saveErr}
		errEvent.App = app // replace with the initial app in case it was changed by the hook
		hookErr := app.OnModelAfterCreateError().Trigger(errEvent)
		if hookErr != nil {
			return errors.Join(saveErr, hookErr)
		}

		return saveErr
	}

	if info := app.completionTx(event, isForAuxDB); info != nil {
		// execute later after the transaction has completed
		info.OnComplete(func(txErr error) error {
			if info.parent != nil {
				event.App = info.parent
			}

			if txErr != nil {
				event.Model.MarkAsNew() // reset "new" state

				return app.OnModelAfterCreateError().Trigger(&ModelErrorEvent{
					ModelEvent: *event,
					Error:      txErr,
				})
			}

			return app.OnModelAfterCreateSuccess().Trigger(event)
		})
	} else if err := event.App.OnModelAfterCreateSuccess().Trigger(event); err != nil {
		return err
	}

	return nil
}

func (app *BaseApp) update(model Model, withValidations bool, isForAuxDB bool) error {
	event := new(ModelEvent)
	event.App = app
	event.Type = ModelEventTypeUpdate
	event.Model = model

	saveErr := app.OnModelUpdate().Trigger(event, func(e *ModelEvent) error {
		// run validations (if any)
		if withValidations {
			validateErr := e.App.Validate(e.Model)
			if validateErr != nil {
				return validateErr
			}
		}

		// db write
		return e.App.OnModelUpdateExecute().Trigger(event, func(e *ModelEvent) error {
			var db dbx.Builder
			if isForAuxDB {
				db = e.App.AuxNonconcurrentDB()
			} else {
				db = e.App.NonconcurrentDB()
			}

			// ruxbase: see record_write.go
			var record *Record
			if !isForAuxDB {
				record = recordOfModel(e.Model)
			}
			// a request record: see record_write.go. A scoped role keeps the plain
			// statement, with the same columns.
			var plainClaim, shared, request bool
			if record != nil {
				record.lastWrite = nil
				request = record.isRequestRecord()
				if request && !isRoleScoped(e.App) {
					return app.saveRequestRecord(e.App, e.Model, record, withValidations)
				}
				if request {
					shared = record.sharesModifiers() || record.needsLock(e.App)
					plainClaim = record.claimArm()
				}
			}

			var written *recordWrite // by the plain statement
			var settleShared func(App, int64) error
			var affected int64 // of a record write
			var once bool      // ruxbase: see retryUnlessOnce
			write := func() error {
				return retryUnlessOnce(&once, func(attempt int) error {
					if m, ok := e.Model.(DBExporter); ok {
						data, err := m.DBExport(e.App)
						if err != nil {
							return err
						}

						// note: for now disallow primary key change for consistency with dbx.ModelQuery.Update()
						if data[idColumn] != e.Model.LastSavedPK() {
							return errors.New("primary key change is not allowed")
						}

						if record != nil {
							record.omitUnchangedIdentity(data) // ruxbase
							ops := allOps(record.pendingModifiers(e.App, nil))
							written = &recordWrite{columns: data, ops: record.takenOps(e.App, ops, nil)}
							written.seq = writeSeq.Add(1)
							if !shared { // else on the locked row, see replaySharedOps
								written.changes = record.omitBaseValues(e.App, data, nil)
							}
							once = e.App.IsTransactional() && record.changesCredentials(data)
						}

						return writeLoginChecked(e.App, record, e.Model, data, func(writeApp App) error { // ruxbase
							if shared {
								var err error
								if settleShared, err = app.replaySharedOps(writeApp, e.Model, record, written, withValidations); err != nil {
									return err
								}
							}

							// ruxbase: see record_cascade.go
							if !isForAuxDB {
								if err := mergeStoredRecord(writeApp, e.Model, data); err != nil {
									return err
								}
							}

							if record != nil {
								if err := record.resolvePlainGuarded(writeApp, e.Model, data); err != nil {
									return err
								}
							}

							writeDB := db
							if writeApp != e.App {
								writeDB = writeApp.NonconcurrentDB()
							}
							var ops []*patchOpID
							if record != nil {
								ops = record.opsIn(writeApp, data, nil)
							}
							var err error
							// ruxbase: see record_references.go
							if validated := validatedRecord(e.Model, withValidations, isForAuxDB); validated != nil {
								affected, err = app.updateRecordRow(writeApp, e.Model, validated, record.pairedVerified(data))
							} else if record != nil {
								affected, err = updatePlainRow(writeDB, e.Model, record.pairedVerified(data))
							} else {
								affected, err = updatePlainRow(writeDB, e.Model, data)
							}
							if err == nil && affected > 0 && request {
								err = record.readWriter(writeApp, e.Model, written) // ruxbase
							}
							if err != nil || affected > 0 {
								trackOutcome(writeApp, ops, err) // ruxbase
							}

							return err
						}, &affected, written)
					}

					return db.Model(e.Model).Update()
				}, defaultMaxLockRetries)
			}

			var err error
			if shared {
				// see record_write_shared.go
				outer := e.App
				attempt := func(int) error {
					return outer.RunInTransaction(func(txApp App) error {
						e.App, db, settleShared = txApp, txApp.NonconcurrentDB(), nil
						if err := write(); err != nil {
							return err
						}
						if settleShared != nil {
							return settleShared(txApp, affected)
						}
						return nil
					})
				}
				if outer.IsTransactional() {
					err = attempt(1) // a retry in the caller's transaction would keep its locks
				} else {
					err = baseLockRetry(attempt, defaultMaxLockRetries)
				}
				e.App = outer
			} else {
				err = write()
			}
			if plainClaim {
				record.settlePlainClaim(e.App, err)
			}
			// a single statement can have been committed
			if err != nil && request && written != nil && appTx(e.App) == nil && isOutcomeUnknownError(err) {
				record.shareUnknown(written, opWriter{}, &writeOutcome{})
			}
			if err == nil && record != nil {
				record.markSaved()
				if written != nil {
					record.settleIdentity(e.App, written.columns)
					if request {
						// the file field removes only the files of written columns
						record.lastWrite = written
					}
					if affected > 0 {
						record.noteStored(e.App, written)
					}
				}
				if record.arm != nil && !record.isArmRow() {
					record.detachArm(e.App)
				}
			}

			return err
		})
	})
	if saveErr != nil {
		errEvent := &ModelErrorEvent{ModelEvent: *event, Error: saveErr}
		errEvent.App = app // replace with the initial app in case it was changed by the hook
		hookErr := app.OnModelAfterUpdateError().Trigger(errEvent)
		if hookErr != nil {
			return errors.Join(saveErr, hookErr)
		}

		return saveErr
	}

	if info := app.completionTx(event, isForAuxDB); info != nil {
		// execute later after the transaction has completed
		info.OnComplete(func(txErr error) error {
			if info.parent != nil {
				event.App = info.parent
			}

			if txErr != nil {
				return app.OnModelAfterUpdateError().Trigger(&ModelErrorEvent{
					ModelEvent: *event,
					Error:      txErr,
				})
			}

			return app.OnModelAfterUpdateSuccess().Trigger(event)
		})
	} else if err := event.App.OnModelAfterUpdateSuccess().Trigger(event); err != nil {
		return err
	}

	return nil
}

// updatePlainRow writes data to the row of the model with a single statement.
func updatePlainRow(db dbx.Builder, model Model, data map[string]any) (int64, error) {
	result, err := db.Update(model.TableName(), data, dbx.HashExp{idColumn: model.LastSavedPK()}).Execute()
	if err != nil {
		return 0, err
	}

	return result.RowsAffected()
}

// ruxbase: completionTx returns the transaction whose end decides the outcome
// of the write of event, or nil if it is committed at once. For a write to the
// main database an auxiliary transaction doesn't count; its app isn't kept for
// the hooks, which would take their writes to it.
func (app *BaseApp) completionTx(event *ModelEvent, isForAuxDB bool) *TxAppInfo {
	if isForAuxDB {
		return app.txInfo
	}

	info := mainTxInfo(app)
	if info == nil && app.txInfo != nil {
		event.App = app.txInfo.parent
	}

	return info
}

func validateCollectionId(app App, optTypes ...string) validation.RuleFunc {
	return func(value any) error {
		id, _ := value.(string)
		if id == "" {
			return nil
		}

		collection := &Collection{}
		if err := app.ModelQuery(collection).Model(id, collection); err != nil {
			return validation.NewError("validation_invalid_collection_id", "Missing or invalid collection.")
		}

		if len(optTypes) > 0 && !slices.Contains(optTypes, collection.Type) {
			return validation.NewError(
				"validation_invalid_collection_type",
				fmt.Sprintf("Invalid collection type - must be %s.", strings.Join(optTypes, ", ")),
			)
		}

		return nil
	}
}

func validateRecordId(app App, collectionNameOrId string) validation.RuleFunc {
	return func(value any) error {
		id, _ := value.(string)
		if id == "" {
			return nil
		}

		collection, err := app.FindCachedCollectionByNameOrId(collectionNameOrId)
		if err != nil {
			return validation.NewError("validation_invalid_collection", "Missing or invalid collection.")
		}

		var exists int

		rowErr := app.ConcurrentDB().Select("(1)").
			From(collection.Name).
			AndWhere(dbx.HashExp{"id": id}).
			Limit(1).
			Row(&exists)

		if rowErr != nil || exists == 0 {
			return validation.NewError("validation_invalid_record", "Missing or invalid record.")
		}

		return nil
	}
}
