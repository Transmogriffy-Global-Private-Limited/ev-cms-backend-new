package driverapplication

import "github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/driverdocs"

// DocumentStore is the shared encrypted file store (moved to driverdocs so
// the CPO document machinery in driverduty uses the same files and key).
type DocumentStore = driverdocs.DocumentStore

// NewDocumentStore opens the shared store; see driverdocs.NewDocumentStore.
func NewDocumentStore(root, keyID string, key []byte) (*DocumentStore, error) {
	return driverdocs.NewDocumentStore(root, keyID, key)
}
