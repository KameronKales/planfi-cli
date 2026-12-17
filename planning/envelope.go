package planning

import (
	"encoding/json"

	"github.com/KameronKales/planfi-cli/internal/storage"
)

// ErrUnsupportedSchemaVersion is returned when decoding a VersionedEnvelope
// whose schemaVersion exceeds the caller's targetVersion or lacks a required
// intermediate upcaster step.
var ErrUnsupportedSchemaVersion = storage.ErrUnsupportedSchemaVersion

// EnvelopeStatus describes whether a revision is live or represents a logical delete.
type EnvelopeStatus string

const (
	// EnvelopeStatusActive indicates a live record revision.
	EnvelopeStatusActive EnvelopeStatus = EnvelopeStatus(storage.EnvelopeStatusActive)
	// EnvelopeStatusTombstoned indicates a logical deletion revision.
	EnvelopeStatusTombstoned EnvelopeStatus = EnvelopeStatus(storage.EnvelopeStatusTombstoned)
)

// VersionedEnvelope wraps a domain payload with immutable revision metadata,
// bi-temporal timestamps, and optional provenance references.
// Its JSON wire format is byte-identical to internal/storage.VersionedEnvelope[T].
type VersionedEnvelope[T any] struct {
	SchemaVersion int            `json:"schemaVersion"`
	Revision      Revision       `json:"revision"`
	Status        EnvelopeStatus `json:"status"`
	EffectiveAt   string         `json:"effectiveAt"`             // strict civil date YYYY-MM-DD
	RecordedAt    string         `json:"recordedAt"`              // UTC RFC3339 or RFC3339Nano
	ActorEntityID string         `json:"actorEntityId,omitempty"` // optional C1/C2 actor provenance
	SourceDocID   string         `json:"sourceDocId,omitempty"`   // optional C2 document provenance
	ProposalID    string         `json:"proposalId,omitempty"`    // optional proposal provenance
	Payload       T              `json:"payload"`
}

// EnvelopeMetadata supplies optional bi-temporal timing and provenance inputs
// when recording a new versioned envelope revision.
type EnvelopeMetadata struct {
	EffectiveAt   string `json:"effectiveAt,omitempty"`
	RecordedAt    string `json:"recordedAt,omitempty"`
	ActorEntityID string `json:"actorEntityId,omitempty"`
	SourceDocID   string `json:"sourceDocId,omitempty"`
	ProposalID    string `json:"proposalId,omitempty"`
}

// UpcasterFunc deterministically transforms a record payload from schema version v
// to schema version v+1. Upcasters must be strictly pure (no clock reads,
// randomness, I/O, or storage writes).
type UpcasterFunc func(payload json.RawMessage) (json.RawMessage, error)

// EncodeEnvelope validates env's metadata and serializes it to canonical UTF-8 JSON
// byte-identical to internal/storage.EncodeEnvelope.
func EncodeEnvelope[T any](env VersionedEnvelope[T]) ([]byte, error) {
	return storage.EncodeEnvelope(storage.VersionedEnvelope[T]{
		SchemaVersion: env.SchemaVersion,
		Revision:      env.Revision.String(),
		Status:        storage.EnvelopeStatus(env.Status),
		EffectiveAt:   env.EffectiveAt,
		RecordedAt:    env.RecordedAt,
		ActorEntityID: env.ActorEntityID,
		SourceDocID:   env.SourceDocID,
		ProposalID:    env.ProposalID,
		Payload:       env.Payload,
	})
}

// DecodeVersioned strictly validates a UTF-8 JSON VersionedEnvelope, runs pure
// sequential upcasters on cloned payload buffers when schemaVersion < targetVersion,
// fails closed with ErrUnsupportedSchemaVersion on schemaVersion > targetVersion or
// missing intermediate upcaster steps, and returns the decoded envelope with
// SchemaVersion set to targetVersion.
func DecodeVersioned[T any](raw []byte, targetVersion int, upcasters map[int]UpcasterFunc) (VersionedEnvelope[T], error) {
	var storageUpcasters map[int]storage.UpcasterFunc
	if len(upcasters) > 0 {
		storageUpcasters = make(map[int]storage.UpcasterFunc, len(upcasters))
		for v, fn := range upcasters {
			if fn != nil {
				storageUpcasters[v] = storage.UpcasterFunc(fn)
			}
		}
	}
	decoded, err := storage.DecodeVersioned[T](raw, targetVersion, storageUpcasters)
	if err != nil {
		return VersionedEnvelope[T]{}, err
	}
	return VersionedEnvelope[T]{
		SchemaVersion: decoded.SchemaVersion,
		Revision:      Revision(decoded.Revision),
		Status:        EnvelopeStatus(decoded.Status),
		EffectiveAt:   decoded.EffectiveAt,
		RecordedAt:    decoded.RecordedAt,
		ActorEntityID: decoded.ActorEntityID,
		SourceDocID:   decoded.SourceDocID,
		ProposalID:    decoded.ProposalID,
		Payload:       decoded.Payload,
	}, nil
}
