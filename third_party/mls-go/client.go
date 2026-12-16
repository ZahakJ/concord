package mls

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"

	"github.com/thomas-vilte/mls-go/ciphersuite"
	"github.com/thomas-vilte/mls-go/credentials"
	mlsext "github.com/thomas-vilte/mls-go/extensions"
	"github.com/thomas-vilte/mls-go/framing"
	"github.com/thomas-vilte/mls-go/group"
	"github.com/thomas-vilte/mls-go/keypackages"
	"github.com/thomas-vilte/mls-go/secrettree"
	filestore "github.com/thomas-vilte/mls-go/storage/file"
	memorystore "github.com/thomas-vilte/mls-go/storage/memory"
	"github.com/thomas-vilte/mls-go/treesync"
)

type clientStore interface {
	group.GroupStorage
	group.KeyStore
}

type combinedStore struct {
	group.GroupStorage
	group.KeyStore
}

func (s combinedStore) Close() error {
	var firstErr error
	if closer, ok := s.GroupStorage.(io.Closer); ok {
		if err := closer.Close(); err != nil {
			firstErr = err
		}
	}
	if closer, ok := s.KeyStore.(io.Closer); ok {
		// Avoid double-closing when both interfaces are backed by the same object.
		if any(s.GroupStorage) != any(s.KeyStore) {
			if err := closer.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

type clientConfig struct {
	storage             clientStore
	credentialValidator group.CredentialValidator
	eventHandler        EventHandler
	paddingSize         int
	cacheStrategy       CacheStrategy
	credentialWithKey   *credentials.CredentialWithKey
	sigKey              *ciphersuite.SignaturePrivateKey
	// ed25519Cred is a Concord-added override (see WithEd25519SignatureKey):
	// a caller-supplied basic credential + deterministic Ed25519 signing key,
	// used so signing survives process restarts.
	ed25519Cred *credentials.CredentialWithKey
	// Concord-added (client_concord_pq.go).
	advertised   []uint16
	exporterPSKs map[string]string
	logger      *slog.Logger
	credentialHandlers  *CredentialHandlerRegistry
	proposalPolicies    *ProposalPolicyRegistry
	// x509CredErr holds any error produced by WithX509Credential so that
	// NewClient can surface it rather than silently falling back to Basic credentials.
	x509CredErr error
}

// ClientOption configures optional Client behavior.
type ClientOption func(*clientConfig)

// WithStorage overrides the default in-memory group/key storage.
func WithStorage(gs group.GroupStorage, ks group.KeyStore) ClientOption {
	return func(cfg *clientConfig) {
		if cfg == nil || gs == nil || ks == nil {
			return
		}
		cfg.storage = combinedStore{GroupStorage: gs, KeyStore: ks}
	}
}

// WithCredentialValidator validates credentials admitted through Client helpers.
func WithCredentialValidator(v group.CredentialValidator) ClientOption {
	return func(cfg *clientConfig) {
		if cfg == nil {
			return
		}
		cfg.credentialValidator = v
	}
}

// WithPaddingSize sets the padding size used for application messages.
func WithPaddingSize(n int) ClientOption {
	return func(cfg *clientConfig) {
		if cfg == nil {
			return
		}
		if n < 0 {
			n = 0
		}
		cfg.paddingSize = n
	}
}

// WithX509Credential configures the client to use an X.509 credential instead of a basic credential.
//
// This currently supports cipher suites that use ECDSA P-256 signatures.
// If the certificate or key is invalid, NewClient will return an error.
func WithX509Credential(certDER []byte, privKey *ecdsa.PrivateKey) ClientOption {
	return func(cfg *clientConfig) {
		if cfg == nil || len(certDER) == 0 || privKey == nil {
			return
		}
		credWithKey, err := credentials.GenerateX509CredentialWithKey(certDER, privKey)
		if err != nil {
			cfg.x509CredErr = fmt.Errorf("WithX509Credential: %w", err)
			return
		}
		// Eagerly validate the certificate DER so NewClient surfaces parse
		// errors immediately rather than deferring them to the first operation.
		if err := credWithKey.Credential.Validate(); err != nil {
			cfg.x509CredErr = fmt.Errorf("WithX509Credential: %w", err)
			return
		}
		cfg.credentialWithKey = credWithKey
		cfg.sigKey = ciphersuite.NewSignaturePrivateKey(privKey)
	}
}

// CacheStrategy controls how the Client caches loaded group state in memory.
type CacheStrategy int

const (
	// CacheNone reloads group state from storage on every operation.
	CacheNone CacheStrategy = iota
	// CacheAlways keeps loaded group state in memory after the first load.
	CacheAlways
)

// WithCacheStrategy sets the in-memory caching strategy for group state.
func WithCacheStrategy(s CacheStrategy) ClientOption {
	return func(cfg *clientConfig) {
		if cfg == nil {
			return
		}
		cfg.cacheStrategy = s
	}
}

// EventType identifies which lifecycle event a GroupEvent describes.
type EventType int

const (
	// EventMemberJoined is emitted when a new member joins the group via Welcome or ExternalJoin.
	EventMemberJoined EventType = iota
	// EventMemberRemoved is emitted when a member is removed from the group.
	EventMemberRemoved
	// EventEpochAdvanced is emitted after every commit that advances the group epoch.
	EventEpochAdvanced
	// EventMessageReceived is emitted when an application message is successfully decrypted.
	EventMessageReceived
	// EventSelfUpdated is emitted after a successful SelfUpdate commit.
	EventSelfUpdated
)

// GroupEvent carries information about a group lifecycle event.
type GroupEvent struct {
	Type           EventType
	GroupID        []byte
	Epoch          uint64
	MemberIdentity []byte
}

// EventHandler is called asynchronously in its own goroutine for each group event.
// The handler must not block and must not call any Client methods, as it runs
// concurrently with the Client's internal lock. Use a buffered channel send or
// a non-blocking update for any state that needs to be updated.
type EventHandler func(event GroupEvent)

// WithEventHandler registers a callback for group lifecycle events.
func WithEventHandler(h EventHandler) ClientOption {
	return func(cfg *clientConfig) {
		if cfg == nil {
			return
		}
		cfg.eventHandler = h
	}
}

// WithLogger sets the logger for the client.
// Uses slog.Default() if not provided.
func WithLogger(logger *slog.Logger) ClientOption {
	return func(cfg *clientConfig) {
		if cfg == nil || logger == nil {
			return
		}
		cfg.logger = logger
	}
}

// WithCredentialHandler registers a custom credential handler for a specific type.
func WithCredentialHandler(t credentials.CredentialType, h CredentialHandler) ClientOption {
	return func(cfg *clientConfig) {
		if cfg == nil || h == nil {
			return
		}
		if cfg.credentialHandlers == nil {
			cfg.credentialHandlers = NewCredentialHandlerRegistry()
		}
		cfg.credentialHandlers.Register(t, h)
	}
}

// WithProposalPolicy registers a proposal policy hook.
func WithProposalPolicy(p ProposalPolicy) ClientOption {
	return func(cfg *clientConfig) {
		if cfg == nil || p == nil {
			return
		}
		if cfg.proposalPolicies == nil {
			cfg.proposalPolicies = NewProposalPolicyRegistry()
		}
		cfg.proposalPolicies.Register(p)
	}
}

var (
	// ErrEmptyIdentity is returned when NewClient receives an empty identity slice.
	ErrEmptyIdentity = errors.New("mls: identity is empty")
	// ErrEmptyGroupID is returned when a group operation receives an empty group ID.
	ErrEmptyGroupID = errors.New("mls: group ID is empty")
	// ErrEmptyKeyPackage is returned when InviteMember receives empty key package bytes.
	ErrEmptyKeyPackage = errors.New("mls: key package is empty")
	// ErrEmptyWelcome is returned when JoinGroup receives empty welcome bytes.
	ErrEmptyWelcome = errors.New("mls: welcome is empty")
	// ErrEmptyGroupInfo is returned when ExternalJoin receives empty GroupInfo bytes.
	ErrEmptyGroupInfo = errors.New("mls: group info is empty")
	// ErrEmptyCommit is returned when ProcessCommit receives empty commit bytes.
	ErrEmptyCommit = errors.New("mls: commit is empty")
	// ErrEmptyCiphertext is returned when ReceiveMessage receives empty ciphertext bytes.
	ErrEmptyCiphertext = errors.New("mls: ciphertext is empty")
	// ErrGroupNotFound is returned when an operation references a group that has not been joined or created.
	ErrGroupNotFound = errors.New("mls: group not found")
	// ErrNoPendingKeyPackage is returned when JoinGroup is called before FreshKeyPackageBytes.
	ErrNoPendingKeyPackage = errors.New("mls: no pending key package available")
	// ErrUnexpectedMessageType is returned when a parsed MLSMessage does not match the expected wire format.
	ErrUnexpectedMessageType = errors.New("mls: unexpected MLS message type")
	// ErrMemberNotFound is returned when a member identity cannot be resolved in the target group.
	ErrMemberNotFound = errors.New("mls: member not found")
	// ErrClientClosed is returned when a closed Client is used.
	ErrClientClosed = errors.New("mls: client is closed")
)

// ErrEpochMismatch is a type alias for group.ErrEpochMismatch, surfaced at the Client level.
type ErrEpochMismatch = group.ErrEpochMismatch

// ErrGroupIDMismatch is a type alias for group.ErrGroupIDMismatch, surfaced at the Client level.
type ErrGroupIDMismatch = group.ErrGroupIDMismatch

// ErrInvalidSignature is a type alias for group.ErrInvalidSignature, surfaced at the Client level.
type ErrInvalidSignature = group.ErrInvalidSignature

// ErrUnknownMember is a type alias for group.ErrUnknownMember, surfaced at the Client level.
type ErrUnknownMember = group.ErrUnknownMember

// ErrDecryptionFailed is a type alias for group.ErrDecryptionFailed, surfaced at the Client level.
type ErrDecryptionFailed = group.ErrDecryptionFailed

// ErrWelcomeNoEncryptedSecrets is re-exported for programmatic error checking.
var ErrWelcomeNoEncryptedSecrets = group.ErrWelcomeNoEncryptedSecrets

// ErrWelcomeMissingPSK is re-exported for programmatic error checking.
var ErrWelcomeMissingPSK = group.ErrWelcomeMissingPSK

// ErrWelcomePSKNotFound is re-exported for programmatic error checking.
var ErrWelcomePSKNotFound = group.ErrWelcomePSKNotFound

// ErrGroupNotOperational is re-exported for programmatic error checking.
var ErrGroupNotOperational = group.ErrGroupNotOperational

// ErrPendingProposals is re-exported for programmatic error checking.
var ErrPendingProposals = group.ErrPendingProposals

// ErrNoPendingCommit is re-exported for programmatic error checking.
var ErrNoPendingCommit = group.ErrNoPendingCommit

// ErrNotACommit is re-exported for programmatic error checking.
var ErrNotACommit = group.ErrNotACommit

// ErrMissingAuthenticatedContent is re-exported for programmatic error checking.
var ErrMissingAuthenticatedContent = group.ErrMissingAuthenticatedContent

// ErrUnknownProposalRef is re-exported for programmatic error checking.
var ErrUnknownProposalRef = group.ErrUnknownProposalRef

// ErrOwnLeafNotFound is re-exported for programmatic error checking.
var ErrOwnLeafNotFound = group.ErrOwnLeafNotFound

// ErrWelcomeInvalidGroupSecrets is re-exported for programmatic error checking.
var ErrWelcomeInvalidGroupSecrets = group.ErrWelcomeInvalidGroupSecrets

// ErrWelcomeJoinerSecretMissing is re-exported for programmatic error checking.
var ErrWelcomeJoinerSecretMissing = group.ErrWelcomeJoinerSecretMissing

// ErrGroupInfoUnmarshal is re-exported for programmatic error checking.
var ErrGroupInfoUnmarshal = group.ErrGroupInfoUnmarshal

// ErrRatchetTreeUnmarshal is re-exported for programmatic error checking.
var ErrRatchetTreeUnmarshal = group.ErrRatchetTreeUnmarshal

// ErrRequiredExtensionMissing is re-exported for programmatic error checking.
var ErrRequiredExtensionMissing = group.ErrRequiredExtensionMissing

// ErrJoinerLeafNotFound is re-exported for programmatic error checking.
var ErrJoinerLeafNotFound = group.ErrJoinerLeafNotFound

// ErrConfirmationTagMismatch is re-exported for programmatic error checking.
var ErrConfirmationTagMismatch = group.ErrConfirmationTagMismatch

// IsEpochMismatch reports whether err contains an ErrEpochMismatch.
func IsEpochMismatch(err error) bool {
	var target *group.ErrEpochMismatch
	return errors.As(err, &target)
}

// IsGroupIDMismatch reports whether err contains an ErrGroupIDMismatch.
func IsGroupIDMismatch(err error) bool {
	var target *group.ErrGroupIDMismatch
	return errors.As(err, &target)
}

// IsInvalidSignature reports whether err contains an ErrInvalidSignature.
func IsInvalidSignature(err error) bool {
	var target *group.ErrInvalidSignature
	return errors.As(err, &target)
}

// IsUnknownMember reports whether err contains an ErrUnknownMember.
func IsUnknownMember(err error) bool {
	var target *group.ErrUnknownMember
	return errors.As(err, &target)
}

// IsDecryptionFailed reports whether err contains an ErrDecryptionFailed.
func IsDecryptionFailed(err error) bool {
	var target *group.ErrDecryptionFailed
	return errors.As(err, &target)
}

// IsWelcomeNoEncryptedSecrets reports whether err contains an ErrWelcomeNoEncryptedSecrets.
func IsWelcomeNoEncryptedSecrets(err error) bool {
	return errors.Is(err, group.ErrWelcomeNoEncryptedSecrets)
}

// IsWelcomeMissingPSK reports whether err contains an ErrWelcomeMissingPSK.
func IsWelcomeMissingPSK(err error) bool {
	return errors.Is(err, group.ErrWelcomeMissingPSK)
}

// IsWelcomePSKNotFound reports whether err contains an ErrWelcomePSKNotFound.
func IsWelcomePSKNotFound(err error) bool {
	return errors.Is(err, group.ErrWelcomePSKNotFound)
}

// IsGroupNotOperational reports whether err contains an ErrGroupNotOperational.
func IsGroupNotOperational(err error) bool {
	return errors.Is(err, group.ErrGroupNotOperational)
}

// IsPendingProposals reports whether err contains an ErrPendingProposals.
func IsPendingProposals(err error) bool {
	return errors.Is(err, group.ErrPendingProposals)
}

// ReceivedMessage is the result of a successful ReceiveMessage or ReceiveMessageWithAAD call.
type ReceivedMessage struct {
	Plaintext         []byte
	AuthenticatedData []byte
	SenderIdentity    []byte
	SenderLeafIdx     uint32
}

// MemberInfo describes a single active member in an MLS group.
type MemberInfo struct {
	LeafIndex  uint32
	Identity   []byte
	SigningKey []byte
}

// groupEntry holds a per-group mutex and optional cached group state.
// The mutex serializes all operations on a single group, allowing concurrent
// operations on different groups to proceed independently.
type groupEntry struct {
	mu    sync.Mutex
	group *group.Group // non-nil only when cacheStrategy == CacheAlways
	// past is the out-of-order decryption window carried from one load of
	// the group to the next when the group is not kept in memory: the stored
	// state leaves it out, so without this every reload had none. See
	// secrettree.PastSecrets.
	past *secrettree.PastSecrets
}

// Client is a high-level, thread-safe facade over the low-level MLS group API.
//
// The Client uses lock striping: a global mutex (mu) protects the map of group
// entries and the pending key packages, while each group entry carries its own
// mutex that serializes operations on that particular group. This allows N groups
// to perform cryptographic operations concurrently.
type Client struct {
	// mu protects closed, pendingKPs, and groupEntries.
	// It is held only for map reads/writes, never during cryptographic operations.
	mu sync.Mutex

	identity []byte
	cs       ciphersuite.CipherSuite

	// These fields are immutable after NewClient returns. Close() does not nil
	// them because in-flight per-group operations may still reference them after
	// the brief global lock section completes.
	credWithKey        *credentials.CredentialWithKey
	sigKey             *ciphersuite.SignaturePrivateKey
	store              clientStore
	validator          group.CredentialValidator
	credentialHandlers *CredentialHandlerRegistry
	proposalPolicies   *ProposalPolicyRegistry
	paddingSize        int
	cacheStrategy      CacheStrategy

	// eventsMu protects events. It is separate from mu because emitEvent
	// must be safe to call while c.mu is held (e.g. from ExternalJoin) and
	// because Close clears events after releasing mu (see Close).
	eventsMu sync.RWMutex
	events   EventHandler

	closed bool
	logger *slog.Logger

	// pendingHandles tracks how many PendingCommitHandles are outstanding.
	// Close waits for all of them to be resolved before closing the store.
	pendingHandles sync.WaitGroup

	pendingKPs   map[string]*pendingEntry
	groupEntries map[string]*groupEntry

	// Concord-added (client_concord_pq.go); immutable after NewClient.
	advertised   []uint16
	exporterPSKs map[string]string
}

// log logs a message at the configured level if a logger is set.
func (c *Client) log(level slog.Level, msg string, args ...any) {
	if c.logger != nil {
		c.logger.Log(context.Background(), level, msg, args...)
	}
}

// groupHex returns a hex-encoded group ID for use in log attributes.
func groupHex(id []byte) string {
	return fmt.Sprintf("%x", id)
}

type pendingEntry struct {
	kp      *keypackages.KeyPackage
	kpPriv  *keypackages.KeyPackagePrivateKeys
	kpBytes []byte
}

// NewClient creates a new high-level MLS client for a single identity.
func NewClient(identity []byte, cs ciphersuite.CipherSuite, opts ...ClientOption) (*Client, error) {
	cfg := clientConfig{storage: memorystore.NewStore()}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	// Surface errors deferred by option functions (e.g. invalid X.509 certificate).
	if cfg.x509CredErr != nil {
		return nil, cfg.x509CredErr
	}
	if cfg.storage == nil {
		cfg.storage = memorystore.NewStore()
	}
	// Use default logger if none provided
	logger := cfg.logger
	if logger == nil {
		logger = slog.Default()
	}
	var (
		credWithKey *credentials.CredentialWithKey
		sigKey      *ciphersuite.SignaturePrivateKey
		err         error
	)
	if cfg.credentialWithKey != nil {
		if cs.SignatureScheme() != ciphersuite.ECDSA_SECP256R1_SHA256 {
			return nil, fmt.Errorf("x509 credentials require an ECDSA P-256 cipher suite")
		}
		credWithKey = cfg.credentialWithKey
		sigKey = cfg.sigKey
	} else if cfg.ed25519Cred != nil {
		// Concord: caller supplied a deterministic Ed25519 signing key.
		if cs.SignatureScheme() != ciphersuite.ED25519 {
			return nil, fmt.Errorf("WithEd25519SignatureKey requires an Ed25519 cipher suite")
		}
		if len(identity) == 0 {
			return nil, ErrEmptyIdentity
		}
		credWithKey = cfg.ed25519Cred // gitleaks:allow (a variable assignment, not a key: generic-api-key false positive)
		sigKey = cfg.sigKey
	} else {
		if len(identity) == 0 {
			return nil, ErrEmptyIdentity
		}
		credWithKey, sigKey, err = credentials.GenerateCredentialWithKeyForCS(identity, cs)
		if err != nil {
			return nil, fmt.Errorf("generating client identity: %w", err)
		}
	}
	clientIdentity := append([]byte(nil), identity...)
	if len(clientIdentity) == 0 {
		clientIdentity = credentialIdentityBytes(credWithKey.Credential)
	}

	// default credential validator — if the caller did not provide one,
	// install a minimal validator that checks structural well-formedness per
	// RFC 9420 §5.3.1 (non-empty identity for Basic, parseable DER for X.509).
	validator := cfg.credentialValidator
	if validator == nil {
		validator = defaultCredentialValidator{}
	}

	return &Client{
		identity:           clientIdentity,
		cs:                 cs,
		credWithKey:        credWithKey,
		sigKey:             sigKey,
		store:              cfg.storage,
		validator:          validator,
		credentialHandlers: cfg.credentialHandlers,
		proposalPolicies:   cfg.proposalPolicies,
		events:             cfg.eventHandler,
		paddingSize:        cfg.paddingSize,
		cacheStrategy:      cfg.cacheStrategy,
		logger:             logger,
		pendingKPs:         make(map[string]*pendingEntry),
		groupEntries:       make(map[string]*groupEntry),
		advertised:         append([]uint16(nil), cfg.advertised...),
		exporterPSKs:       cfg.exporterPSKs,
	}, nil
}

// defaultCredentialValidator is the built-in fallback validator used when the
// caller does not supply a WithCredentialValidator option. It validates structural
// well-formedness per RFC 9420 §5.3.1: known type, non-empty identity (Basic),
// parseable DER (X.509). Full PKI chain validation is application-specific and
// must be provided via WithCredentialValidator.
type defaultCredentialValidator struct{}

func (defaultCredentialValidator) ValidateCredential(_ context.Context, cred *credentials.Credential) error {
	if cred == nil {
		return fmt.Errorf("credential is nil")
	}
	return cred.Validate()
}

// FreshKeyPackageBytes generates a fresh single-use KeyPackage for invitations.
func (c *Client) FreshKeyPackageBytes(ctx context.Context, opts ...keypackages.GenerateOption) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.checkOpen(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	opts = append([]keypackages.GenerateOption{keypackages.WithCapabilityExtensions(c.advertised...)}, opts...) // Concord-added
	kp, kpPriv, err := keypackages.Generate(c.credWithKey, c.cs, opts...)
	if err != nil {
		return nil, fmt.Errorf("generating key package: %w", err)
	}

	kpBytes := kp.Marshal()
	c.pendingKPs[keyPackageFingerprint(kpBytes)] = &pendingEntry{
		kp:      kp,
		kpPriv:  kpPriv,
		kpBytes: cloneBytes(kpBytes),
	}

	return kpBytes, nil
}

// CreateGroup creates a fresh one-member MLS group and returns its group ID.
func (c *Client) CreateGroup(ctx context.Context) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.checkOpen(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	groupID, err := group.NewGroupIDRandom()
	if err != nil {
		return nil, fmt.Errorf("generating group ID: %w", err)
	}
	kp, kpPriv, err := keypackages.Generate(c.credWithKey, c.cs, keypackages.WithCapabilityExtensions(c.advertised...)) // Concord-added option
	if err != nil {
		return nil, fmt.Errorf("generating creator key package: %w", err)
	}
	g, err := group.NewGroup(groupID, c.cs, kp, kpPriv)
	if err != nil {
		return nil, fmt.Errorf("creating group: %w", err)
	}
	g.SetPaddingSize(c.paddingSize)
	c.configureGroup(g) // Concord-added
	entry := &groupEntry{}
	if err := c.persistGroup(ctx, g, entry); err != nil {
		return nil, err
	}
	c.groupEntries[groupCacheKey(groupID)] = entry
	c.log(slog.LevelInfo, "group created", "group", groupHex(groupID.AsSlice()))
	return cloneBytes(groupID.AsSlice()), nil
}

// ErrGroupExists is returned by CreateGroupWithID when the client already
// holds a group under the requested id.
var ErrGroupExists = errors.New("mls: a group with this id already exists")

// CreateGroupWithID is CreateGroup with a group id the caller chooses. It
// refuses an id the client already holds, so a new group never replaces one.
func (c *Client) CreateGroupWithID(ctx context.Context, groupIDBytes []byte) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.checkOpen(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(groupIDBytes) == 0 {
		return nil, ErrEmptyGroupID
	}
	groupID := group.NewGroupID(cloneBytes(groupIDBytes))
	if _, err := c.store.LoadGroupState(ctx, groupID); err == nil {
		return nil, ErrGroupExists
	} else if !isGroupStateNotFound(err) {
		return nil, fmt.Errorf("loading group state: %w", err)
	}
	kp, kpPriv, err := keypackages.Generate(c.credWithKey, c.cs, keypackages.WithCapabilityExtensions(c.advertised...)) // Concord-added option
	if err != nil {
		return nil, fmt.Errorf("generating creator key package: %w", err)
	}
	g, err := group.NewGroup(groupID, c.cs, kp, kpPriv)
	if err != nil {
		return nil, fmt.Errorf("creating group: %w", err)
	}
	g.SetPaddingSize(c.paddingSize)
	c.configureGroup(g) // Concord-added
	entry := &groupEntry{}
	if err := c.persistGroup(ctx, g, entry); err != nil {
		return nil, err
	}
	c.groupEntries[groupCacheKey(groupID)] = entry
	c.log(slog.LevelInfo, "group created", "group", groupHex(groupID.AsSlice()))
	return cloneBytes(groupID.AsSlice()), nil
}

// CreateGroupWithExtensions creates a fresh one-member MLS group using the
// provided GroupID, creator KeyPackage bytes, and GroupContext extensions.
func (c *Client) CreateGroupWithExtensions(ctx context.Context, groupIDBytes, keyPackageBytes []byte, extensions []group.Extension) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.checkOpen(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(groupIDBytes) == 0 {
		return nil, ErrEmptyGroupID
	}
	if len(keyPackageBytes) == 0 {
		return nil, ErrEmptyKeyPackage
	}

	pe, ok := c.pendingKPs[keyPackageFingerprint(keyPackageBytes)]
	if !ok || pe == nil || pe.kp == nil || pe.kpPriv == nil {
		return nil, ErrNoPendingKeyPackage
	}

	groupID := group.NewGroupID(cloneBytes(groupIDBytes))
	g, err := group.NewGroup(groupID, c.cs, pe.kp, pe.kpPriv, group.WithExtensions(extensions))
	if err != nil {
		return nil, fmt.Errorf("creating group with extensions: %w", err)
	}
	g.SetPaddingSize(c.paddingSize)
	entry := &groupEntry{}
	if err := c.persistGroup(ctx, g, entry); err != nil {
		return nil, err
	}
	c.groupEntries[groupCacheKey(groupID)] = entry
	return cloneBytes(groupID.AsSlice()), nil
}

// CreateGroupWithExternalSender creates a fresh one-member MLS group that includes
// an external_senders extension built from a raw external sender payload.
//
// externalSenderBytes is the wire encoding of a single ExternalSender entry:
// VL(signature_key) || Credential_inline (no outer senders<V> wrapper).
// This is the format typically sent by a delivery service in its initial handshake.
func (c *Client) CreateGroupWithExternalSender(ctx context.Context, groupIDBytes, keyPackageBytes, externalSenderBytes []byte) ([]byte, error) {
	sender, err := mlsext.ParseSingleExternalSender(externalSenderBytes)
	if err != nil {
		return nil, fmt.Errorf("parsing external sender: %w", err)
	}

	ext := mlsext.NewExternalSendersExtension()
	if err := ext.AddSender(*sender); err != nil {
		return nil, fmt.Errorf("building external senders extension: %w", err)
	}
	genericExt, err := ext.ToExtension()
	if err != nil {
		return nil, fmt.Errorf("converting external senders extension: %w", err)
	}

	return c.CreateGroupWithExtensions(ctx, groupIDBytes, keyPackageBytes, []group.Extension{*genericExt})
}

// InviteMember adds a member and returns the commit bytes to broadcast plus
// the welcome bytes for the joiner.
//
// Internally this calls AddMember (RFC 9420 §12.1.1) followed by an immediate
// Commit (§12.4). The Welcome encapsulates the group secrets encrypted to the
// new member's init key via HPKE (§11.2). Both the commit and the welcome must
// be delivered by the application — the commit to all current members, the
// welcome only to the new member.
func (c *Client) InviteMember(ctx context.Context, groupID, memberKeyPackageBytes []byte) (commit, welcome []byte, err error) {
	if len(memberKeyPackageBytes) == 0 {
		return nil, nil, ErrEmptyKeyPackage
	}

	c.mu.Lock()
	if err := c.checkOpen(); err != nil {
		c.mu.Unlock()
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return nil, nil, err
	}
	entry := c.getOrCreateEntryLocked(groupCacheKeyBytes(groupID))
	c.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()

	g, err := c.loadGroupEntry(ctx, groupID, entry)
	if err != nil {
		return nil, nil, err
	}

	memberKP, err := keypackages.UnmarshalKeyPackage(memberKeyPackageBytes)
	if err != nil {
		return nil, nil, fmt.Errorf("unmarshaling member key package: %w", err)
	}
	if err := c.validateCredential(ctx, memberKP.LeafNode.Credential); err != nil {
		return nil, nil, err
	}
	if err := c.reviewProposal(ctx, g, ReviewableProposal{
		Type:   group.ProposalTypeAdd,
		Sender: cloneBytes(c.identity),
		Add: &AddProposalInfo{
			KeyPackage: cloneBytes(memberKeyPackageBytes),
			Identity:   credentialIdentityBytes(memberKP.LeafNode.Credential),
		},
	}); err != nil {
		return nil, nil, fmt.Errorf("proposal policy rejected add: %w", err)
	}

	if _, err := g.AddMember(memberKP); err != nil {
		return nil, nil, fmt.Errorf("adding member: %w", err)
	}
	commit, welcome, err2 := c.commitPendingProposals(ctx, g, entry)
	if err2 == nil {
		c.log(slog.LevelInfo, "member invited", "group", groupHex(groupID), "epoch", g.Epoch().AsUint64(), "identity", credentialIdentityBytes(memberKP.LeafNode.Credential))
	}
	return commit, welcome, err2
}

// JoinGroup joins a group from a Welcome message (RFC 9420 §11.2).
//
// The Welcome must have been generated for a KeyPackage produced by a prior
// call to [Client.FreshKeyPackageBytes]. JoinGroup matches the Welcome to the
// most recently generated pending KeyPackage — if no match is found,
// [ErrNoPendingKeyPackage] is returned.
func (c *Client) JoinGroup(ctx context.Context, welcomeBytes []byte) ([]byte, error) {
	return c.joinGroup(ctx, welcomeBytes, nil, nil)
}

// ErrWrongGroup is returned by JoinGroupAs when the Welcome is for a group
// other than the one the caller named.
var ErrWrongGroup = errors.New("mls: the welcome is for another group")

// JoinGroupAs is JoinGroup for a caller that knows which group it is joining:
// the Welcome is processed, and if the group it is for is not want, nothing
// is stored — no state for that group is created or replaced — and
// ErrWrongGroup is returned. The pending KeyPackage stays pending.
func (c *Client) JoinGroupAs(ctx context.Context, welcomeBytes, want []byte) ([]byte, error) {
	if len(want) == 0 {
		return nil, ErrEmptyGroupID
	}
	return c.joinGroup(ctx, welcomeBytes, want, nil)
}

// joinGroup's jo is Concord-added (client_concord_pq.go): a resumption
// secret to join with, and a last word on the joined group before it is
// stored.
func (c *Client) joinGroup(ctx context.Context, welcomeBytes, want []byte, jo *JoinOptions) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.checkOpen(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(welcomeBytes) == 0 {
		return nil, ErrEmptyWelcome
	}
	if len(c.pendingKPs) == 0 {
		return nil, ErrNoPendingKeyPackage
	}
	welcome, err := parseWelcomeBytes(welcomeBytes)
	if err != nil {
		return nil, err
	}

	var joinedGroup *group.Group
	var matchKey string
	var joinMatchErr error
	for key, pe := range c.pendingKPs {
		g, joinErr := group.JoinFromWelcomeWithContext(ctx, welcome, pe.kp, pe.kpPriv, jo.psksFor(pe.kpBytes))
		if joinErr != nil {
			if errors.Is(joinErr, group.ErrWelcomeMissingPSK) || errors.Is(joinErr, group.ErrWelcomePSKNotFound) {
				// The welcome is for this key package and names a
				// pre-shared key we were not given: say so, instead of
				// "no pending key package".
				joinMatchErr = joinErr
			}
			continue
		}
		if err := c.validateGroupMembers(ctx, g); err != nil {
			joinMatchErr = err
			continue
		}
		g.SetPaddingSize(c.paddingSize)
		joinedGroup = g
		matchKey = key
		break
	}
	if joinedGroup == nil {
		if joinMatchErr != nil {
			return nil, joinMatchErr
		}
		return nil, ErrNoPendingKeyPackage
	}
	if want != nil && !bytes.Equal(joinedGroup.ID().AsSlice(), want) {
		return nil, ErrWrongGroup
	}
	if jo != nil && jo.Check != nil {
		// Nothing is stored yet, and the key package stays pending.
		if err := jo.Check(c.pendingKPs[matchKey].kpBytes, joinedGroup); err != nil {
			return nil, err
		}
	}
	c.configureGroup(joinedGroup)
	// A pre-shared key handed over for the welcome has done its work.
	for id := range c.exporterPSKs {
		joinedGroup.DropCachedPsk([]byte(id))
	}
	entry := &groupEntry{}
	if err := c.persistGroup(ctx, joinedGroup, entry); err != nil {
		return nil, err
	}
	c.groupEntries[groupCacheKey(joinedGroup.ID())] = entry
	delete(c.pendingKPs, matchKey)
	c.log(slog.LevelInfo, "joined group", "group", groupHex(joinedGroup.ID().AsSlice()), "epoch", joinedGroup.Epoch().AsUint64())
	return cloneBytes(joinedGroup.ID().AsSlice()), nil
}

// ProposeAddMember stores an Add proposal locally and returns a signed PublicMessage.
func (c *Client) ProposeAddMember(ctx context.Context, groupID, memberKPBytes []byte) ([]byte, error) {
	if len(memberKPBytes) == 0 {
		return nil, ErrEmptyKeyPackage
	}

	c.mu.Lock()
	if err := c.checkOpen(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	entry := c.getOrCreateEntryLocked(groupCacheKeyBytes(groupID))
	c.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()

	g, err := c.loadGroupEntry(ctx, groupID, entry)
	if err != nil {
		return nil, err
	}
	memberKP, err := keypackages.UnmarshalKeyPackage(memberKPBytes)
	if err != nil {
		return nil, fmt.Errorf("unmarshaling member key package: %w", err)
	}
	if err := c.validateCredential(ctx, memberKP.LeafNode.Credential); err != nil {
		return nil, err
	}
	if err := c.reviewProposal(ctx, g, ReviewableProposal{
		Type:   group.ProposalTypeAdd,
		Sender: cloneBytes(c.identity),
		Add: &AddProposalInfo{
			KeyPackage: cloneBytes(memberKPBytes),
			Identity:   credentialIdentityBytes(memberKP.LeafNode.Credential),
		},
	}); err != nil {
		return nil, fmt.Errorf("proposal policy rejected add: %w", err)
	}
	proposal, err := g.AddMember(memberKP)
	if err != nil {
		return nil, fmt.Errorf("adding member proposal: %w", err)
	}
	msg, err := g.SignProposalAsPublicMessage(proposal, c.sigKey)
	if err != nil {
		return nil, fmt.Errorf("signing add proposal: %w", err)
	}
	if err := c.persistGroup(ctx, g, entry); err != nil {
		return nil, err
	}
	return msg, nil
}

// ProposeRemoveMember stores a Remove proposal locally and returns a signed PublicMessage.
func (c *Client) ProposeRemoveMember(ctx context.Context, groupID, memberIdentity []byte) ([]byte, error) {
	c.mu.Lock()
	if err := c.checkOpen(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	entry := c.getOrCreateEntryLocked(groupCacheKeyBytes(groupID))
	c.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()

	g, err := c.loadGroupEntry(ctx, groupID, entry)
	if err != nil {
		return nil, err
	}
	leafIndex, err := findMemberLeafIndexByIdentity(g, memberIdentity)
	if err != nil {
		return nil, err
	}
	if err := c.reviewProposal(ctx, g, ReviewableProposal{
		Type:   group.ProposalTypeRemove,
		Sender: cloneBytes(c.identity),
		Remove: &RemoveProposalInfo{RemovedIndex: uint32(leafIndex), Identity: cloneBytes(memberIdentity)},
	}); err != nil {
		return nil, fmt.Errorf("proposal policy rejected remove: %w", err)
	}
	proposal, err := g.RemoveMember(leafIndex)
	if err != nil {
		return nil, fmt.Errorf("creating remove proposal: %w", err)
	}
	msg, err := g.SignProposalAsPublicMessage(proposal, c.sigKey)
	if err != nil {
		return nil, fmt.Errorf("signing remove proposal: %w", err)
	}
	if err := c.persistGroup(ctx, g, entry); err != nil {
		return nil, err
	}
	return msg, nil
}

// CommitPendingProposals commits all currently stored proposals in one operation.
// Use WithGroupInfoParams to customize the Welcome extensions.
func (c *Client) CommitPendingProposals(ctx context.Context, groupID []byte, opts ...CommitPendingProposalOption) (commit, welcome []byte, err error) {
	cfg := defaultCommitPendingConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	c.mu.Lock()
	if err := c.checkOpen(); err != nil {
		c.mu.Unlock()
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return nil, nil, err
	}
	entry := c.getOrCreateEntryLocked(groupCacheKeyBytes(groupID))
	c.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()

	g, err := c.loadGroupEntry(ctx, groupID, entry)
	if err != nil {
		return nil, nil, err
	}
	return c.commitPendingProposalsWithConfig(ctx, g, entry, cfg)
}

// ProcessCommit applies a commit from another existing group member.
func (c *Client) ProcessCommit(ctx context.Context, groupID, commitBytes []byte) error {
	return c.processCommit(ctx, groupID, commitBytes, nil)
}

// processCommit's check is Concord-added (client_concord_pq.go): a last word
// on the moved group before it is stored.
func (c *Client) processCommit(ctx context.Context, groupID, commitBytes []byte, check CommitCheck) error {
	if len(commitBytes) == 0 {
		return ErrEmptyCommit
	}

	c.mu.Lock()
	if err := c.checkOpen(); err != nil {
		c.mu.Unlock()
		return err
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return err
	}
	entry := c.getOrCreateEntryLocked(groupCacheKeyBytes(groupID))
	c.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()

	g, err := c.loadGroupEntry(ctx, groupID, entry)
	if err != nil {
		return err
	}
	oldEpoch := g.Epoch().AsUint64()
	c.log(slog.LevelDebug, "processing commit", "group", groupHex(groupID), "epoch", oldEpoch, "bytes", len(commitBytes))
	msg, err := framing.UnmarshalMLSMessage(commitBytes)
	if err != nil {
		c.log(slog.LevelWarn, "processing commit failed: parse error", "group", groupHex(groupID), "error", err)
		return fmt.Errorf("parsing commit message: %w", err)
	}
	var ac *framing.AuthenticatedContent
	var senderLeafIdx treesync.LeafIndex
	if pubMsg, ok := msg.AsPublic(); ok {
		if g.EpochSecrets() != nil && g.EpochSecrets().MembershipKey != nil {
			if err := pubMsg.VerifyMembershipTagWithContext(
				g.CipherSuite(),
				g.EpochSecrets().MembershipKey,
				g.GroupContext().Marshal(),
			); err != nil {
				c.log(slog.LevelWarn, "processing commit failed: membership tag", "group", groupHex(groupID), "error", err)
				return fmt.Errorf("verifying membership tag: %w", err)
			}
		}
		ac = &framing.AuthenticatedContent{
			WireFormat:   framing.WireFormatPublicMessage,
			Content:      pubMsg.Content,
			Auth:         pubMsg.Auth,
			GroupContext: g.GroupContext().Marshal(),
		}
		senderLeafIdx = treesync.LeafIndex(pubMsg.Content.Sender.LeafIndex)
	} else if privMsg, ok := msg.AsPrivate(); ok {
		if g.EpochSecrets() == nil || g.EpochSecrets().SenderDataSecret == nil {
			c.log(slog.LevelWarn, "processing private commit failed: missing sender data secret", "group", groupHex(groupID))
			return fmt.Errorf("sender_data_secret not available for private commit")
		}
		if g.SecretTree() == nil {
			c.log(slog.LevelWarn, "processing private commit failed: missing secret tree", "group", groupHex(groupID))
			return fmt.Errorf("secret tree not available for private commit")
		}
		decrypted, err := framing.Decrypt(privMsg, framing.DecryptParams{
			CipherSuite:      g.CipherSuite(),
			SenderDataSecret: g.EpochSecrets().SenderDataSecret,
			SecretTree:       g.SecretTree(),
			GroupContext:     g.GroupContext().Marshal(),
		})
		if err != nil {
			c.log(slog.LevelWarn, "processing private commit failed: decrypt error", "group", groupHex(groupID), "error", err)
			return fmt.Errorf("decrypting private commit: %w", err)
		}
		ac = decrypted
		ac.WireFormat = framing.WireFormatPrivateMessage
		senderLeafIdx = treesync.LeafIndex(ac.Content.Sender.LeafIndex)
	} else {
		return ErrUnexpectedMessageType
	}
	var before []group.TreeLeaf // Concord-added
	if check != nil {
		before = g.TreeLeaves()
	}
	if err := g.ProcessReceivedCommit(ac, senderLeafIdx, g.MyLeafEncryptionKey()); err != nil {
		c.forgetCached(entry) // Concord-added: g may be half-moved
		c.log(slog.LevelWarn, "processing commit failed: group processing error", "group", groupHex(groupID), "error", err)
		return fmt.Errorf("processing received commit: %w", err)
	}
	if check != nil {
		// Concord-added: nothing is stored yet, and the cached group (if
		// any) is dropped, so a refusal leaves the epoch where it was.
		if err := check(before, g); err != nil {
			c.forgetCached(entry)
			return err
		}
	}
	if err := c.persistGroup(ctx, g, entry); err != nil {
		c.forgetCached(entry) // Concord-added: memory must not run ahead of storage
		c.log(slog.LevelWarn, "processing commit failed: persist error", "group", groupHex(groupID), "error", err)
		return err
	}
	c.log(slog.LevelDebug, "processed commit", "group", groupHex(groupID), "from_epoch", oldEpoch, "to_epoch", g.Epoch().AsUint64())
	return nil
}

// ProcessPublicMessage applies a proposal or commit received as a public MLS message.
func (c *Client) ProcessPublicMessage(ctx context.Context, groupID, messageBytes []byte) error {
	c.mu.Lock()
	if err := c.checkOpen(); err != nil {
		c.mu.Unlock()
		return err
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return err
	}
	entry := c.getOrCreateEntryLocked(groupCacheKeyBytes(groupID))
	c.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()

	g, err := c.loadGroupEntry(ctx, groupID, entry)
	if err != nil {
		return err
	}
	oldEpoch := g.Epoch().AsUint64()
	c.log(slog.LevelDebug, "processing public message", "group", groupHex(groupID), "epoch", oldEpoch, "bytes", len(messageBytes))
	msg, err := framing.UnmarshalMLSMessage(messageBytes)
	if err != nil {
		c.log(slog.LevelWarn, "processing public message failed: parse error", "group", groupHex(groupID), "error", err)
		return fmt.Errorf("parsing public message: %w", err)
	}
	pubMsg, ok := msg.AsPublic()
	if !ok {
		c.log(slog.LevelWarn, "processing public message failed: unexpected type", "group", groupHex(groupID))
		return ErrUnexpectedMessageType
	}
	if err := g.ProcessPublicMessage(pubMsg); err != nil {
		c.log(slog.LevelWarn, "processing public message failed: group processing error", "group", groupHex(groupID), "error", err)
		return fmt.Errorf("processing public message: %w", err)
	}
	if pubMsg.Content.ContentType() == framing.ContentTypeProposal {
		reviewable, reviewErr := c.reviewableProposalFromPublicMessage(g, pubMsg)
		if reviewErr != nil {
			return reviewErr
		}
		if err := c.reviewProposal(ctx, g, reviewable); err != nil {
			acForRef := &framing.AuthenticatedContent{
				WireFormat: framing.WireFormatPublicMessage,
				Content:    pubMsg.Content,
				Auth:       pubMsg.Auth,
			}
			g.RevokeProposal(group.ComputeProposalRef(acForRef.Marshal(), g.CipherSuite()))
			return fmt.Errorf("proposal policy rejected received proposal: %w", err)
		}
	}
	if err := c.persistGroup(ctx, g, entry); err != nil {
		c.log(slog.LevelWarn, "processing public message failed: persist error", "group", groupHex(groupID), "error", err)
		return err
	}
	c.log(slog.LevelDebug, "processed public message", "group", groupHex(groupID), "from_epoch", oldEpoch, "to_epoch", g.Epoch().AsUint64())
	return nil
}

// SendMessageOption configures the behavior of a single SendMessage call.
type SendMessageOption func(*sendMessageConfig)

type sendMessageConfig struct {
	aad     []byte
	padding int
}

// WithPadding sets custom padding size for the message.
func WithPadding(size int) SendMessageOption {
	return func(cfg *sendMessageConfig) {
		cfg.padding = size
	}
}

// WithAAD sets authenticated data for the message.
func WithAAD(aad []byte) SendMessageOption {
	return func(cfg *sendMessageConfig) {
		cfg.aad = cloneBytes(aad)
	}
}

// SendMessage encrypts an application message for the given group.
// Use WithAAD for authenticated data, WithPadding for custom padding.
func (c *Client) SendMessage(ctx context.Context, groupID, plaintext []byte, opts ...SendMessageOption) ([]byte, error) {
	cfg := &sendMessageConfig{padding: c.paddingSize}
	for _, opt := range opts {
		if opt != nil {
			opt(cfg)
		}
	}

	c.mu.Lock()
	if err := c.checkOpen(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	entry := c.getOrCreateEntryLocked(groupCacheKeyBytes(groupID))
	c.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()

	g, err := c.loadGroupEntry(ctx, groupID, entry)
	if err != nil {
		return nil, err
	}

	var pm *framing.PrivateMessage
	var err2 error
	if len(cfg.aad) > 0 {
		pm, err2 = g.SendMessage(plaintext, c.sigKey, group.WithAAD(cfg.aad))
	} else {
		pm, err2 = g.SendMessage(plaintext, c.sigKey)
	}
	if err2 != nil {
		return nil, fmt.Errorf("sending message: %w", err2)
	}
	if err := c.persistGroup(ctx, g, entry); err != nil {
		return nil, err
	}
	return framing.NewMLSMessagePrivate(pm).Marshal(), nil
}

// SendMessageWithAAD encrypts an application message with authenticated associated data.
//
// Deprecated: use SendMessage with WithAAD option instead.
func (c *Client) SendMessageWithAAD(ctx context.Context, groupID, plaintext, authenticatedData []byte) ([]byte, error) {
	return c.SendMessage(ctx, groupID, plaintext, WithAAD(authenticatedData))
}

// ReceiveMessage decrypts an application message for the given group.
func (c *Client) ReceiveMessage(ctx context.Context, groupID, ciphertextBytes []byte) (received *ReceivedMessage, err error) {
	if len(ciphertextBytes) == 0 {
		return nil, ErrEmptyCiphertext
	}

	c.mu.Lock()
	if err := c.checkOpen(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	entry := c.getOrCreateEntryLocked(groupCacheKeyBytes(groupID))
	c.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()

	g, err := c.loadGroupEntry(ctx, groupID, entry)
	if err != nil {
		return nil, err
	}
	if c.cacheStrategy != CacheAlways {
		// Concord: carry the out-of-order window across reloads (see
		// secrettree.PastSecrets). Handed back however the call ends; a
		// message that failed part-way does not consume its generation.
		before := entry.past
		g.AdoptPastSecrets(before)
		entry.past = nil
		defer func() {
			if received != nil {
				entry.past = g.TakePastSecrets(true)
			} else {
				entry.past = g.TakePastSecrets(false).KeepReplaysOf(before)
			}
		}()
	}
	msg, err := framing.UnmarshalMLSMessage(ciphertextBytes)
	if err != nil {
		return nil, fmt.Errorf("parsing ciphertext: %w", err)
	}
	pm, ok := msg.AsPrivate()
	if !ok {
		return nil, ErrUnexpectedMessageType
	}
	plaintext, authenticatedData, senderLeafIdx, err := g.ReceiveApplicationMessage(pm)
	if err != nil {
		return nil, fmt.Errorf("receiving message: %w", err)
	}
	member, ok := g.GetMember(group.LeafNodeIndex(senderLeafIdx))
	if !ok || member == nil {
		return nil, fmt.Errorf("sender %d not found in group", senderLeafIdx)
	}
	if err := c.persistGroup(ctx, g, entry); err != nil {
		return nil, err
	}
	received = &ReceivedMessage{
		Plaintext:         cloneBytes(plaintext),
		AuthenticatedData: cloneBytes(authenticatedData),
		SenderIdentity:    credentialIdentityBytes(member.Credential),
		SenderLeafIdx:     uint32(senderLeafIdx),
	}
	c.emitEvent(GroupEvent{
		Type:           EventMessageReceived,
		GroupID:        g.ID().AsSlice(),
		Epoch:          g.Epoch().AsUint64(),
		MemberIdentity: received.SenderIdentity,
	})
	return received, nil
}

// RemoveMember removes a member by credential identity and returns the commit
// bytes to broadcast (RFC 9420 §12.1.3).
//
// The removed member can no longer decrypt messages after this epoch — this is
// the mechanism for post-compromise security when a device is lost or a member
// is revoked. The commit advances the epoch and ratchets the key material.
func (c *Client) RemoveMember(ctx context.Context, groupID, memberIdentity []byte) ([]byte, error) {
	c.mu.Lock()
	if err := c.checkOpen(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	entry := c.getOrCreateEntryLocked(groupCacheKeyBytes(groupID))
	c.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()

	g, err := c.loadGroupEntry(ctx, groupID, entry)
	if err != nil {
		return nil, err
	}
	leafIndex, err := findMemberLeafIndexByIdentity(g, memberIdentity)
	if err != nil {
		return nil, err
	}
	if err := c.reviewProposal(ctx, g, ReviewableProposal{
		Type:   group.ProposalTypeRemove,
		Sender: cloneBytes(c.identity),
		Remove: &RemoveProposalInfo{RemovedIndex: uint32(leafIndex), Identity: cloneBytes(memberIdentity)},
	}); err != nil {
		return nil, fmt.Errorf("proposal policy rejected remove: %w", err)
	}
	if _, err := g.RemoveMember(leafIndex); err != nil {
		return nil, fmt.Errorf("creating remove proposal: %w", err)
	}
	commit, err := c.commitCurrentState(ctx, g, entry, "creating remove commit")
	if err != nil {
		return nil, err
	}
	c.log(slog.LevelInfo, "member removed", "group", groupHex(g.ID().AsSlice()), "epoch", g.Epoch().AsUint64(), "identity", memberIdentity)
	c.emitEvent(GroupEvent{Type: EventMemberRemoved, GroupID: g.ID().AsSlice(), Epoch: g.Epoch().AsUint64(), MemberIdentity: memberIdentity})
	c.emitEvent(GroupEvent{Type: EventEpochAdvanced, GroupID: g.ID().AsSlice(), Epoch: g.Epoch().AsUint64()})
	return commit, nil
}

// SelfUpdate rotates the local member's leaf encryption key and returns the
// commit bytes to broadcast (RFC 9420 §12.1.2).
//
// A self-update is the primary mechanism for post-compromise security: it
// replaces the member's HPKE encryption key in the ratchet tree, forcing a
// new UpdatePath derivation that other members cannot derive from old state.
// Applications should call SelfUpdate periodically or after suspected compromise.
func (c *Client) SelfUpdate(ctx context.Context, groupID []byte) ([]byte, error) {
	c.mu.Lock()
	if err := c.checkOpen(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	entry := c.getOrCreateEntryLocked(groupCacheKeyBytes(groupID))
	c.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()

	g, err := c.loadGroupEntry(ctx, groupID, entry)
	if err != nil {
		return nil, err
	}
	if _, err := g.SelfUpdate(c.sigKey); err != nil {
		return nil, fmt.Errorf("creating self-update proposal: %w", err)
	}
	commit, err := c.commitCurrentState(ctx, g, entry, "creating self-update commit")
	if err != nil {
		return nil, err
	}
	c.log(slog.LevelInfo, "self update committed", "group", groupHex(g.ID().AsSlice()), "epoch", g.Epoch().AsUint64())
	c.emitEvent(GroupEvent{Type: EventSelfUpdated, GroupID: g.ID().AsSlice(), Epoch: g.Epoch().AsUint64(), MemberIdentity: cloneBytes(c.identity)})
	c.emitEvent(GroupEvent{Type: EventEpochAdvanced, GroupID: g.ID().AsSlice(), Epoch: g.Epoch().AsUint64()})
	return commit, nil
}

// LeaveGroup removes the caller from the group and returns the commit bytes to
// broadcast (RFC 9420 §12.1.3).
//
// The commit advances the epoch and ratchets the key material, ensuring the
// departing member can no longer decrypt future messages. The returned commit
// must be delivered to all remaining group members via the Delivery Service.
//
// After a successful leave, the local group state is deleted.
func (c *Client) LeaveGroup(ctx context.Context, groupID []byte) ([]byte, error) {
	c.mu.Lock()
	if err := c.checkOpen(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	if len(groupID) == 0 {
		c.mu.Unlock()
		return nil, ErrEmptyGroupID
	}
	entry := c.getOrCreateEntryLocked(groupCacheKeyBytes(groupID))
	c.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()

	g, err := c.loadGroupEntry(ctx, groupID, entry)
	if err != nil {
		return nil, err
	}
	ownLeaf := g.OwnLeafIndex()
	if _, err := g.RemoveMember(ownLeaf); err != nil {
		return nil, fmt.Errorf("creating self-remove proposal: %w", err)
	}
	commit, err := c.commitCurrentState(ctx, g, entry, "creating leave commit")
	if err != nil {
		return nil, err
	}
	// Delete local state now that the commit has been created.
	gID := group.NewGroupID(cloneBytes(groupID))
	if err := c.store.DeleteGroupState(ctx, gID); err != nil {
		return nil, fmt.Errorf("deleting group state: %w", err)
	}
	delete(c.groupEntries, groupCacheKeyBytes(groupID))
	c.log(slog.LevelInfo, "left group", "group", groupHex(groupID), "epoch", g.Epoch().AsUint64())
	c.emitEvent(GroupEvent{Type: EventMemberRemoved, GroupID: g.ID().AsSlice(), Epoch: g.Epoch().AsUint64(), MemberIdentity: cloneBytes(c.identity)})
	c.emitEvent(GroupEvent{Type: EventEpochAdvanced, GroupID: g.ID().AsSlice(), Epoch: g.Epoch().AsUint64()})
	return commit, nil
}

// Epoch returns the current epoch number of the group.
func (c *Client) Epoch(ctx context.Context, groupID []byte) (uint64, error) {
	c.mu.Lock()
	if err := c.checkOpen(); err != nil {
		c.mu.Unlock()
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return 0, err
	}
	entry := c.getOrCreateEntryLocked(groupCacheKeyBytes(groupID))
	c.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()

	g, err := c.loadGroupEntry(ctx, groupID, entry)
	if err != nil {
		return 0, err
	}
	return g.Epoch().AsUint64(), nil
}

// OwnLeafIndex returns the caller's leaf index in the ratchet tree for the given group.
func (c *Client) OwnLeafIndex(ctx context.Context, groupID []byte) (uint32, error) {
	c.mu.Lock()
	if err := c.checkOpen(); err != nil {
		c.mu.Unlock()
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return 0, err
	}
	entry := c.getOrCreateEntryLocked(groupCacheKeyBytes(groupID))
	c.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()

	g, err := c.loadGroupEntry(ctx, groupID, entry)
	if err != nil {
		return 0, err
	}
	return uint32(g.OwnLeafIndex()), nil
}

// CancelPendingProposals discards all locally stored proposals without committing them.
// This is useful when the application decides to abort a batch of membership changes.
func (c *Client) CancelPendingProposals(ctx context.Context, groupID []byte) error {
	c.mu.Lock()
	if err := c.checkOpen(); err != nil {
		c.mu.Unlock()
		return err
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return err
	}
	entry := c.getOrCreateEntryLocked(groupCacheKeyBytes(groupID))
	c.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()

	g, err := c.loadGroupEntry(ctx, groupID, entry)
	if err != nil {
		return err
	}
	g.ClearProposals()
	return c.persistGroup(ctx, g, entry)
}

// RevokeProposals removes pending proposals identified by their ProposalRef
// (RFC 9420 §12.4). Idempotent: refs that aren't found are silently skipped.
// A ProposalRef is a public hash, not secret material, so it's safe to pass
// around and log.
func (c *Client) RevokeProposals(ctx context.Context, groupID []byte, refs [][]byte) error {
	c.mu.Lock()
	if err := c.checkOpen(); err != nil {
		c.mu.Unlock()
		return err
	}

	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return err
	}

	entry := c.getOrCreateEntryLocked(groupCacheKeyBytes(groupID))
	c.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()

	g, err := c.loadGroupEntry(ctx, groupID, entry)
	if err != nil {
		return err
	}

	var removed int
	for _, ref := range refs {
		if len(ref) == 0 {
			continue
		}
		if g.RevokeProposal(ref) {
			removed++
		}
	}
	c.log(slog.LevelDebug, "revoked in-flight proposals",
		"group", groupHex(groupID), "requested", len(refs), "removed", removed)
	return c.persistGroup(ctx, g, entry)
}

// ListMembers returns all active members in the group.
func (c *Client) ListMembers(ctx context.Context, groupID []byte) ([]MemberInfo, error) {
	c.mu.Lock()
	if err := c.checkOpen(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	entry := c.getOrCreateEntryLocked(groupCacheKeyBytes(groupID))
	c.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()

	g, err := c.loadGroupEntry(ctx, groupID, entry)
	if err != nil {
		return nil, err
	}
	members := g.GetMembers()
	out := make([]MemberInfo, 0, len(members))
	for _, member := range members {
		out = append(out, memberInfoFromGroup(g, member))
	}
	return out, nil
}

// VerifyCommit checks, without applying it, that commitBytes is a commit for
// this group at the group's CURRENT epoch, framed as a PublicMessage from a
// member, signed by that member's leaf in the current tree and carrying a valid
// membership tag for this epoch. A commit that passes was made by a member of
// this epoch holding that leaf's signature key, whether or not this client can
// go on to process it (a commit whose path secrets it cannot decrypt, for
// instance).
func (c *Client) VerifyCommit(ctx context.Context, groupID, commitBytes []byte) error {
	_, _, err := c.verifyCommit(ctx, groupID, commitBytes)
	return err
}

// VerifyOwnCommit is VerifyCommit for a commit this client's own leaf made: it
// also requires the sender to be this client's own leaf index in the current
// tree, and that leaf's signature key to be this client's own signature key.
// Credential bytes alone do not identify this client's leaf.
func (c *Client) VerifyOwnCommit(ctx context.Context, groupID, commitBytes []byte) error {
	g, pub, err := c.verifyCommit(ctx, groupID, commitBytes)
	if err != nil {
		return err
	}
	sender := group.LeafNodeIndex(pub.Content.Sender.LeafIndex)
	if sender != g.OwnLeafIndex() {
		return fmt.Errorf("commit sender leaf %d is not this client's leaf %d", sender, g.OwnLeafIndex())
	}
	own := c.credWithKey.SignatureKeyBytes
	if len(own) == 0 || !bytes.Equal(g.MemberSigningKey(sender), own) {
		return fmt.Errorf("commit sender leaf does not carry this client's signature key")
	}
	return nil
}

// verifyCommit is the shared body of VerifyCommit and VerifyOwnCommit. It
// returns the group state it verified against and the parsed message.
func (c *Client) verifyCommit(ctx context.Context, groupID, commitBytes []byte) (*group.Group, *framing.PublicMessage, error) {
	if len(commitBytes) == 0 {
		return nil, nil, ErrEmptyCommit
	}
	c.mu.Lock()
	if err := c.checkOpen(); err != nil {
		c.mu.Unlock()
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return nil, nil, err
	}
	entry := c.getOrCreateEntryLocked(groupCacheKeyBytes(groupID))
	c.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()

	g, err := c.loadGroupEntry(ctx, groupID, entry)
	if err != nil {
		return nil, nil, err
	}
	msg, err := framing.UnmarshalMLSMessage(commitBytes)
	if err != nil {
		return nil, nil, fmt.Errorf("parsing commit message: %w", err)
	}
	pub, ok := msg.AsPublic()
	if !ok {
		return nil, nil, fmt.Errorf("commit is not a public message")
	}
	if pub.Content.ContentType() != framing.ContentTypeCommit {
		return nil, nil, fmt.Errorf("message is not a commit")
	}
	if pub.Content.Sender.Type != framing.SenderTypeMember {
		return nil, nil, fmt.Errorf("commit sender is not a member")
	}
	if !bytes.Equal(pub.Content.GroupID, groupID) {
		return nil, nil, fmt.Errorf("commit is for another group")
	}
	if pub.Content.Epoch != g.Epoch().AsUint64() {
		return nil, nil, fmt.Errorf("commit epoch %d is not the current epoch %d", pub.Content.Epoch, g.Epoch().AsUint64())
	}
	if err := g.VerifyPublicMessage(pub); err != nil {
		return nil, nil, err
	}
	return g, pub, nil
}

// Export derives exporter secret material for the current epoch using the
// MLS-Exporter (RFC 9420 §8.5).
//
// The exporter allows applications to derive shared secrets from the group's
// epoch secret for use outside of MLS — for example, to key a DTLS session,
// derive an application-layer MAC key, or negotiate a sub-protocol.
// Different (label, context) pairs produce independent secrets.
func (c *Client) Export(ctx context.Context, groupID []byte, label string, exportContext []byte, length int) ([]byte, error) {
	c.mu.Lock()
	if err := c.checkOpen(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	entry := c.getOrCreateEntryLocked(groupCacheKeyBytes(groupID))
	c.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()

	g, err := c.loadGroupEntry(ctx, groupID, entry)
	if err != nil {
		return nil, err
	}
	secret, err := g.Export(label, exportContext, length)
	if err != nil {
		return nil, fmt.Errorf("exporting secret: %w", err)
	}
	return cloneBytes(secret), nil
}

// EpochAuthenticator returns the epoch authenticator for the current epoch
// (RFC 9420 §8.2).
//
// The epoch authenticator is a per-epoch shared secret that can be used to
// verify that two group members are in the same epoch — for example, by
// displaying a safety number or feeding it into a channel binding protocol.
// It changes with every commit.
func (c *Client) EpochAuthenticator(ctx context.Context, groupID []byte) ([]byte, error) {
	c.mu.Lock()
	if err := c.checkOpen(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	entry := c.getOrCreateEntryLocked(groupCacheKeyBytes(groupID))
	c.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()

	g, err := c.loadGroupEntry(ctx, groupID, entry)
	if err != nil {
		return nil, err
	}
	return cloneBytes(g.EpochAuthenticator()), nil
}

// GroupInfo returns a signed GroupInfo structure encoded as MLSMessage bytes
// (RFC 9420 §12.4.3).
//
// GroupInfo is required for External Joins (§12.4.3.2) and can optionally
// carry the full ratchet tree (§12.4.3.3) to avoid the joiner needing to
// reconstruct it from the Delivery Service. Pass the bytes out-of-band to
// a joiner who will call [Client.ExternalJoin].
func (c *Client) GroupInfo(ctx context.Context, groupID []byte) ([]byte, error) {
	c.mu.Lock()
	if err := c.checkOpen(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	entry := c.getOrCreateEntryLocked(groupCacheKeyBytes(groupID))
	c.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()

	g, err := c.loadGroupEntry(ctx, groupID, entry)
	if err != nil {
		return nil, err
	}
	gi, err := g.GetGroupInfo(c.sigKey)
	if err != nil {
		return nil, fmt.Errorf("building group info: %w", err)
	}
	return gi.Marshal(), nil
}

// ExternalJoin performs an External Commit to join a group without a Welcome
// (RFC 9420 §12.4.3.2).
//
// An external joiner uses the ExternalPub HPKE key from the GroupInfo to inject
// fresh entropy into the key schedule without knowing any existing member's
// private keys. The returned commit bytes must be broadcast to all current
// members so they can process the new epoch.
func (c *Client) ExternalJoin(ctx context.Context, groupInfoBytes []byte) (groupID, commit []byte, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.checkOpen(); err != nil {
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if len(groupInfoBytes) == 0 {
		return nil, nil, ErrEmptyGroupInfo
	}
	groupInfo, err := group.UnmarshalGroupInfo(groupInfoBytes)
	if err != nil {
		return nil, nil, fmt.Errorf("unmarshaling group info: %w", err)
	}
	g, staged, err := group.ExternalCommit(
		groupInfo,
		groupInfo.GroupContext.CipherSuite,
		c.sigKey,
		c.sigKey.PublicKey(),
		nil,
		c.credWithKey.Credential,
	)
	if err != nil {
		return nil, nil, fmt.Errorf("creating external commit: %w", err)
	}
	if err := c.validateGroupMembers(ctx, g); err != nil {
		return nil, nil, err
	}
	g.SetPaddingSize(c.paddingSize)
	entry := &groupEntry{}
	if err := c.persistGroup(ctx, g, entry); err != nil {
		return nil, nil, err
	}
	c.groupEntries[groupCacheKey(g.ID())] = entry
	c.emitEvent(GroupEvent{Type: EventEpochAdvanced, GroupID: g.ID().AsSlice(), Epoch: g.Epoch().AsUint64()})
	pm := &framing.PublicMessage{
		Content: staged.AuthenticatedContent().Content,
		Auth:    staged.AuthenticatedContent().Auth,
	}
	return cloneBytes(g.ID().AsSlice()), framing.NewMLSMessagePublic(pm).Marshal(), nil
}

// Close releases all resources held by the Client.
// After Close, the Client must not be used.
//
// Close waits for any outstanding PendingCommitHandles to be resolved via
// ConfirmPendingCommit or DiscardPendingCommit before closing the underlying
// store. This prevents a race where a handle's persistGroup call races with
// the store being closed.
func (c *Client) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.identity = nil
	c.pendingKPs = nil
	c.groupEntries = nil
	c.mu.Unlock()

	c.eventsMu.Lock()
	c.events = nil
	c.eventsMu.Unlock()

	// Wait for all outstanding PendingCommitHandles to finish. We release c.mu
	// first so that Confirm/Discard can still acquire entry.mu and call Done().
	c.pendingHandles.Wait()

	if closer, ok := any(c.store).(io.Closer); ok {
		if err := closer.Close(); err != nil {
			return err
		}
	}
	return nil
}

// getOrCreateEntryLocked returns an existing groupEntry for the given cache key,
// or creates and stores a new one. Must be called with c.mu held (write lock).
func (c *Client) getOrCreateEntryLocked(cacheKey string) *groupEntry {
	if entry, ok := c.groupEntries[cacheKey]; ok {
		return entry
	}
	entry := &groupEntry{}
	c.groupEntries[cacheKey] = entry
	return entry
}

// loadGroupEntry loads group state from storage (or the in-memory cache).
// Must be called with entry.mu held.
func (c *Client) loadGroupEntry(ctx context.Context, groupIDBytes []byte, entry *groupEntry) (*group.Group, error) {
	if len(groupIDBytes) == 0 {
		return nil, ErrEmptyGroupID
	}
	if c.cacheStrategy == CacheAlways && entry.group != nil {
		entry.group.SetPaddingSize(c.paddingSize)
		return entry.group, nil
	}
	groupID := group.NewGroupID(cloneBytes(groupIDBytes))
	state, err := c.store.LoadGroupState(ctx, groupID)
	if err != nil {
		if isGroupStateNotFound(err) {
			return nil, ErrGroupNotFound
		}
		return nil, fmt.Errorf("loading group state: %w", err)
	}
	g, err := group.UnmarshalGroupState(state)
	if err != nil {
		return nil, fmt.Errorf("unmarshaling group state: %w", err)
	}
	g.SetPaddingSize(c.paddingSize)
	c.configureGroup(g) // Concord-added
	if c.cacheStrategy == CacheAlways {
		entry.group = g
	}
	return g, nil
}

// persistGroup marshals and saves group state, and updates the in-memory cache.
// For per-group operations this is called with entry.mu held.
// For global-lock operations (CreateGroup, JoinGroup, ExternalJoin) it is called
// with c.mu held exclusively, which also provides the necessary exclusion.
//
// Concord-added: the caller's context is not allowed to cut a persist short.
// The three writes below are one change; a cancellation between them would
// leave the group state stored and report an error, and a caller that reads
// "error" as "not stored" would then act on a belief that is false.
func (c *Client) persistGroup(ctx context.Context, g *group.Group, entry *groupEntry) error {
	ctx = context.WithoutCancel(ctx)
	state, err := g.MarshalState()
	if err != nil {
		return fmt.Errorf("marshaling group state: %w", err)
	}
	groupID := g.ID()
	if err := c.store.SaveGroupState(ctx, groupID, state); err != nil {
		return fmt.Errorf("saving group state: %w", err)
	}
	if err := c.store.StoreSignatureKey(ctx, groupID, c.sigKey); err != nil {
		return fmt.Errorf("saving signature key: %w", err)
	}
	leafKey := g.MyLeafEncryptionKey()
	if len(leafKey) > 0 {
		if err := c.store.StoreLeafEncryptionKey(ctx, groupID, g.OwnLeafIndex(), leafKey); err != nil {
			return fmt.Errorf("saving leaf encryption key: %w", err)
		}
	}
	if c.cacheStrategy == CacheAlways {
		entry.group = g
	}
	return nil
}

func parseWelcomeBytes(data []byte) (*group.Welcome, error) {
	if len(data) == 0 {
		return nil, ErrEmptyWelcome
	}
	msg, err := framing.UnmarshalMLSMessage(data)
	if err == nil {
		if len(msg.Welcome) == 0 {
			return nil, ErrUnexpectedMessageType
		}
		welcome, err := group.UnmarshalWelcome(msg.Welcome)
		if err != nil {
			return nil, fmt.Errorf("unmarshaling welcome: %w", err)
		}
		return welcome, nil
	}
	welcome, rawErr := group.UnmarshalWelcome(data)
	if rawErr != nil {
		return nil, fmt.Errorf("unmarshaling welcome: %w", rawErr)
	}
	return welcome, nil
}

func cloneBytes(in []byte) []byte {
	if in == nil {
		return nil
	}
	out := make([]byte, len(in))
	copy(out, in)
	return out
}

func keyPackageFingerprint(kpBytes []byte) string {
	sum := sha256.Sum256(kpBytes)
	return hex.EncodeToString(sum[:])
}

func groupCacheKey(groupID *group.ID) string {
	if groupID == nil {
		return ""
	}
	return groupCacheKeyBytes(groupID.AsSlice())
}

func groupCacheKeyBytes(groupID []byte) string {
	return hex.EncodeToString(groupID)
}

func (c *Client) emitEvent(event GroupEvent) {
	if c == nil {
		return
	}
	c.eventsMu.RLock()
	handler := c.events
	c.eventsMu.RUnlock()
	if handler == nil {
		return
	}
	cloned := GroupEvent{
		Type:           event.Type,
		GroupID:        cloneBytes(event.GroupID),
		Epoch:          event.Epoch,
		MemberIdentity: cloneBytes(event.MemberIdentity),
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				// The EventHandler panicked. Log it if a logger is available,
				// then swallow the panic - a misbehaving handler must not crash
				// the calling goroutine or leave the Client in an inconsistent state.
				c.log(slog.LevelWarn, "event handler panicked", "panic", r)
			}
		}()
		handler(cloned)
	}()
}

func isGroupStateNotFound(err error) bool {
	return errors.Is(err, memorystore.ErrGroupStateNotFound) || errors.Is(err, filestore.ErrGroupStateNotFound)
}

func credentialIdentityBytes(cred *credentials.Credential) []byte {
	if cred == nil {
		return nil
	}

	switch cred.Type() {
	case credentials.BasicCredential:
		return cloneBytes(cred.Identity)
	case credentials.X509Credential:
		if len(cred.Certificates) == 0 {
			return nil
		}
		return cloneBytes(cred.Certificates[0])
	default:
		return nil
	}
}

func memberInfoFromGroup(g *group.Group, member *group.Member) MemberInfo {
	if member == nil {
		return MemberInfo{}
	}
	signingKey := cloneBytes(g.MemberSigningKey(member.LeafIndex))
	if len(signingKey) == 0 && member.KeyPackage != nil && member.KeyPackage.LeafNode != nil {
		signingKey = cloneBytes(member.KeyPackage.LeafNode.SignatureKeyBytes)
	}

	return MemberInfo{
		LeafIndex:  uint32(member.LeafIndex),
		Identity:   credentialIdentityBytes(member.Credential),
		SigningKey: signingKey,
	}
}

func (c *Client) commitCurrentState(ctx context.Context, g *group.Group, entry *groupEntry, errContext string) ([]byte, error) {
	oldEpoch := g.Epoch().AsUint64()
	staged, err := g.Commit(c.sigKey, c.sigKey.PublicKey(), nil)
	if err != nil {
		c.log(slog.LevelDebug, "commit failed", "group", groupHex(g.ID().AsSlice()), "epoch", oldEpoch, "context", errContext, "error", err)
		return nil, fmt.Errorf("%s: %w", errContext, err)
	}
	if err := g.MergeCommit(staged); err != nil {
		c.log(slog.LevelDebug, "merge commit failed", "group", groupHex(g.ID().AsSlice()), "epoch", oldEpoch, "error", err)
		return nil, fmt.Errorf("merging own commit: %w", err)
	}
	if err := c.persistGroup(ctx, g, entry); err != nil {
		c.log(slog.LevelWarn, "persist after commit failed", "group", groupHex(g.ID().AsSlice()), "epoch", g.Epoch().AsUint64(), "error", err)
		return nil, err
	}
	c.log(slog.LevelDebug, "commit applied", "group", groupHex(g.ID().AsSlice()), "from_epoch", oldEpoch, "to_epoch", g.Epoch().AsUint64(), "context", errContext)
	commitMsg := framing.NewMLSMessagePublic(&framing.PublicMessage{
		Content:       staged.AuthenticatedContent().Content,
		Auth:          staged.AuthenticatedContent().Auth,
		MembershipTag: staged.MembershipTag(),
	})
	return commitMsg.Marshal(), nil
}

// CommitPendingProposalsOptions controls the behavior of CommitPendingProposalsWithOptions.
type CommitPendingProposalsOptions struct {
	// GroupInfoOptions controls which extensions are included in the Welcome's GroupInfo.
	// By default, all RFC 9420 extensions are included.
	GroupInfoOptions []group.InfoOption
}

// commitPendingConfig holds the configuration for commit operations.
type commitPendingConfig struct {
	groupInfoOpts []group.InfoOption
}

// CommitPendingProposalOption configures CommitPendingProposals behavior.
type CommitPendingProposalOption func(*commitPendingConfig)

// WithGroupInfoParams controls which extensions are included in the Welcome's GroupInfo.
func WithGroupInfoParams(opts ...group.InfoOption) CommitPendingProposalOption {
	return func(cfg *commitPendingConfig) {
		cfg.groupInfoOpts = append(cfg.groupInfoOpts, opts...)
	}
}

func defaultCommitPendingConfig() commitPendingConfig {
	return commitPendingConfig{}
}

// commitPendingOptionsForCommit produces GroupInfoOption slice from CommitPendingProposalsOptions.
func commitPendingOptionsForCommit(opts CommitPendingProposalsOptions) []group.InfoOption {
	return append([]group.InfoOption(nil), opts.GroupInfoOptions...)
}

// PendingCommitHandle represents a commit that has been generated but not yet
// applied to local group state, per RFC 9420 §14.
//
// The handle is in-memory only and is not persisted across process restarts.
// The application MUST call either ConfirmPendingCommit or DiscardPendingCommit
// exactly once to release the group from StatePendingCommit.
type PendingCommitHandle struct {
	c                *Client
	g                *group.Group
	entry            *groupEntry
	staged           *group.StagedCommit
	commitBytes      []byte
	newMemberKPs     []*keypackages.KeyPackage
	opts             CommitPendingProposalsOptions
	joinIdentities   [][]byte
	removeIdentities [][]byte
}

// CommitBytes returns the serialized MLS Commit message to send to the Delivery Service.
func (h *PendingCommitHandle) CommitBytes() []byte { return h.commitBytes }

// CommitPendingProposalsStaged generates a commit per RFC 9420 §14 WITHOUT applying
// it to local state. This is the RFC-compliant alternative to CommitPendingProposals.
//
// The returned handle must be passed to ConfirmPendingCommit after the Delivery
// Service accepts the commit, or to DiscardPendingCommit if it is rejected.
// While a handle is pending, the group cannot send messages or create new proposals.
//
// The Welcome message (if any) is not generated until ConfirmPendingCommit is called,
// ensuring it is never delivered before the commit is accepted.
//
// WARNING: The handle is in-memory only. If the process restarts before Confirm or
// Discard is called, the pending state is lost and the group must be re-loaded.
func (c *Client) CommitPendingProposalsStaged(ctx context.Context, groupID []byte) (*PendingCommitHandle, error) {
	c.mu.Lock()
	if err := c.checkOpen(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	entry := c.getOrCreateEntryLocked(groupCacheKeyBytes(groupID))
	c.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()

	g, err := c.loadGroupEntry(ctx, groupID, entry)
	if err != nil {
		return nil, err
	}
	if err := c.reviewStoredProposals(ctx, g); err != nil {
		return nil, err
	}

	// Collect identities for events emitted on confirmation.
	joinIdentities := make([][]byte, 0)
	removeIdentities := make([][]byte, 0)
	for _, stored := range g.StoredProposals() {
		if stored.Proposal == nil {
			continue
		}
		switch stored.Proposal.Type {
		case group.ProposalTypeAdd:
			if stored.Proposal.Add != nil && stored.Proposal.Add.KeyPackage != nil && stored.Proposal.Add.KeyPackage.LeafNode != nil {
				joinIdentities = append(joinIdentities, credentialIdentityBytes(stored.Proposal.Add.KeyPackage.LeafNode.Credential))
			}
		case group.ProposalTypeRemove:
			if stored.Proposal.Remove != nil {
				if member, ok := g.GetMember(stored.Proposal.Remove.Removed); ok && member != nil {
					removeIdentities = append(removeIdentities, credentialIdentityBytes(member.Credential))
				}
			}
		}
	}

	// Generate the commit — does NOT modify the group's epoch or key material.
	// Group transitions to StatePendingCommit.
	staged, err := g.Commit(c.sigKey, c.sigKey.PublicKey(), nil)
	if err != nil {
		return nil, fmt.Errorf("creating staged commit: %w", err)
	}

	commitMsg := framing.NewMLSMessagePublic(&framing.PublicMessage{
		Content:       staged.AuthenticatedContent().Content,
		Auth:          staged.AuthenticatedContent().Auth,
		MembershipTag: staged.MembershipTag(),
	})

	var newMemberKPs []*keypackages.KeyPackage
	for _, prop := range staged.Proposals() {
		if prop.Type == group.ProposalTypeAdd && prop.Add != nil {
			newMemberKPs = append(newMemberKPs, prop.Add.KeyPackage)
		}
	}

	// Pin the in-memory group in the entry so Confirm/Discard can find it
	// without re-loading from storage (which only stores StateOperational state).
	entry.group = g

	// Track outstanding handle so Close() can wait for it to be resolved.
	c.pendingHandles.Add(1)

	return &PendingCommitHandle{
		c:                c,
		g:                g,
		entry:            entry,
		staged:           staged,
		commitBytes:      commitMsg.Marshal(),
		newMemberKPs:     newMemberKPs,
		joinIdentities:   joinIdentities,
		removeIdentities: removeIdentities,
	}, nil
}

// ConfirmPendingCommit applies a staged commit after the Delivery Service has
// accepted it. This merges the commit into local group state, generates the
// Welcome message for any new members, persists the group, and emits events.
//
// Returns the serialized Welcome message (nil if the commit has no Add proposals).
func (c *Client) ConfirmPendingCommit(ctx context.Context, handle *PendingCommitHandle) ([]byte, error) {
	if handle == nil {
		return nil, fmt.Errorf("nil pending commit handle")
	}

	handle.entry.mu.Lock()
	defer handle.entry.mu.Unlock()

	g := handle.g

	if err := g.MergeCommit(handle.staged); err != nil {
		return nil, fmt.Errorf("merging staged commit: %w", err)
	}

	var welcomeBytes []byte
	if len(handle.newMemberKPs) > 0 {
		welcomeOpts := []group.CreateWelcomeOption{
			group.WithJoinerSecret(handle.staged.JoinerSecret()),
			group.WithPSKIDs(handle.staged.PskIDs()),
			group.WithPSKSecret(handle.staged.RawPskSecret()),
			group.WithStagedCommit(handle.staged),
		}
		if infoOpts := commitPendingOptionsForCommit(handle.opts); len(infoOpts) > 0 {
			welcomeOpts = append(welcomeOpts, group.WithGroupInfoOptions(infoOpts...))
		}
		welcomeObj, err := g.CreateWelcomeWithOpts(handle.newMemberKPs, c.sigKey, welcomeOpts...)
		if err != nil {
			return nil, fmt.Errorf("creating welcome: %w", err)
		}
		msg := framing.MLSMessage{Welcome: welcomeObj.Marshal()}
		welcomeBytes = msg.Marshal()
	}

	if err := c.persistGroup(ctx, g, handle.entry); err != nil {
		return nil, err
	}

	for _, identity := range handle.joinIdentities {
		c.emitEvent(GroupEvent{Type: EventMemberJoined, GroupID: g.ID().AsSlice(), Epoch: g.Epoch().AsUint64(), MemberIdentity: identity})
	}
	for _, identity := range handle.removeIdentities {
		c.emitEvent(GroupEvent{Type: EventMemberRemoved, GroupID: g.ID().AsSlice(), Epoch: g.Epoch().AsUint64(), MemberIdentity: identity})
	}
	c.emitEvent(GroupEvent{Type: EventEpochAdvanced, GroupID: g.ID().AsSlice(), Epoch: g.Epoch().AsUint64()})

	// For CacheNone strategy, clear the pinned group so subsequent loads use storage.
	if c.cacheStrategy != CacheAlways {
		handle.entry.group = nil
	}

	// Signal that this handle has been resolved so Close() can proceed.
	if handle.c != nil {
		handle.c.pendingHandles.Done()
	}

	return welcomeBytes, nil
}

// DiscardPendingCommit rolls back a staged commit after the Delivery Service
// rejects it or a conflicting commit wins the epoch.
//
// The group returns to StateOperational. Stored proposals are preserved so the
// application can re-commit (possibly after applying the winning commit first).
func (c *Client) DiscardPendingCommit(ctx context.Context, handle *PendingCommitHandle) error {
	if handle == nil {
		return fmt.Errorf("nil pending commit handle")
	}

	handle.entry.mu.Lock()
	defer handle.entry.mu.Unlock()

	g := handle.g

	if err := g.DiscardPendingCommit(); err != nil {
		return fmt.Errorf("discarding pending commit: %w", err)
	}

	// Persist the group back in StateOperational so subsequent loads see the
	// pre-commit state with proposals still intact.
	if err := c.persistGroup(ctx, g, handle.entry); err != nil {
		return err
	}

	if c.cacheStrategy != CacheAlways {
		handle.entry.group = nil
	}

	// Signal that this handle has been resolved so Close() can proceed.
	if handle.c != nil {
		handle.c.pendingHandles.Done()
	}

	return nil
}

// CommitPendingProposalsWithOptions commits pending proposals with fine-grained control.
// Use this when you need to customize the Welcome message (e.g., omit extensions not needed by your protocol).
func (c *Client) CommitPendingProposalsWithOptions(ctx context.Context, groupID []byte, opts CommitPendingProposalsOptions) (commit, welcome []byte, err error) {
	c.mu.Lock()
	if err := c.checkOpen(); err != nil {
		c.mu.Unlock()
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return nil, nil, err
	}
	entry := c.getOrCreateEntryLocked(groupCacheKeyBytes(groupID))
	c.mu.Unlock()

	entry.mu.Lock()
	defer entry.mu.Unlock()

	g, err := c.loadGroupEntry(ctx, groupID, entry)
	if err != nil {
		return nil, nil, err
	}
	return c.commitPendingProposalsWithOptions(ctx, g, entry, opts)
}

func (c *Client) commitPendingProposals(ctx context.Context, g *group.Group, entry *groupEntry) (commit, welcome []byte, err error) {
	return c.commitPendingProposalsWithConfig(ctx, g, entry, defaultCommitPendingConfig())
}

func (c *Client) commitPendingProposalsWithConfig(ctx context.Context, g *group.Group, entry *groupEntry, cfg commitPendingConfig) (commit, welcome []byte, err error) {
	opts := CommitPendingProposalsOptions{
		GroupInfoOptions: cfg.groupInfoOpts,
	}
	return c.commitPendingProposalsWithOptions(ctx, g, entry, opts)
}

func (c *Client) commitPendingProposalsWithOptions(ctx context.Context, g *group.Group, entry *groupEntry, opts CommitPendingProposalsOptions) (commit, welcome []byte, err error) {
	oldEpoch := g.Epoch().AsUint64()
	if err := c.reviewStoredProposals(ctx, g); err != nil {
		return nil, nil, err
	}
	joinIdentities := make([][]byte, 0)
	removeIdentities := make([][]byte, 0)
	for _, stored := range g.StoredProposals() {
		if stored.Proposal == nil {
			continue
		}
		switch stored.Proposal.Type {
		case group.ProposalTypeAdd:
			if stored.Proposal.Add != nil && stored.Proposal.Add.KeyPackage != nil && stored.Proposal.Add.KeyPackage.LeafNode != nil {
				joinIdentities = append(joinIdentities, credentialIdentityBytes(stored.Proposal.Add.KeyPackage.LeafNode.Credential))
			}
		case group.ProposalTypeRemove:
			if stored.Proposal.Remove != nil {
				if member, ok := g.GetMember(stored.Proposal.Remove.Removed); ok && member != nil {
					removeIdentities = append(removeIdentities, credentialIdentityBytes(member.Credential))
				}
			}
		}
	}

	staged, err := g.Commit(c.sigKey, c.sigKey.PublicKey(), nil)
	if err != nil {
		c.log(slog.LevelDebug, "commit pending proposals failed", "group", groupHex(g.ID().AsSlice()), "epoch", oldEpoch, "error", err)
		return nil, nil, fmt.Errorf("creating commit: %w", err)
	}

	var newMemberKPs []*keypackages.KeyPackage
	for _, prop := range staged.Proposals() {
		if prop.Type == group.ProposalTypeAdd && prop.Add != nil {
			newMemberKPs = append(newMemberKPs, prop.Add.KeyPackage)
		}
	}

	joinerSecret := staged.JoinerSecret()
	if err := g.MergeCommit(staged); err != nil {
		c.log(slog.LevelDebug, "merge pending proposals commit failed", "group", groupHex(g.ID().AsSlice()), "epoch", oldEpoch, "error", err)
		return nil, nil, fmt.Errorf("merging own commit: %w", err)
	}

	c.log(slog.LevelDebug,
		"epoch advanced",
		"group", groupHex(g.ID().AsSlice()),
		"from_epoch", oldEpoch,
		"to_epoch", g.Epoch().AsUint64(),
		"proposal_count", len(staged.Proposals()),
	)

	commitMsg := framing.NewMLSMessagePublic(&framing.PublicMessage{
		Content:       staged.AuthenticatedContent().Content,
		Auth:          staged.AuthenticatedContent().Auth,
		MembershipTag: staged.MembershipTag(),
	})
	commitBytes := commitMsg.Marshal()

	if len(newMemberKPs) == 0 {
		if err := c.persistGroup(ctx, g, entry); err != nil {
			c.log(slog.LevelWarn, "persist after commit failed", "group", groupHex(g.ID().AsSlice()), "epoch", g.Epoch().AsUint64(), "error", err)
			return nil, nil, err
		}
		for _, identity := range removeIdentities {
			c.emitEvent(GroupEvent{Type: EventMemberRemoved, GroupID: g.ID().AsSlice(), Epoch: g.Epoch().AsUint64(), MemberIdentity: identity})
		}
		c.emitEvent(GroupEvent{Type: EventEpochAdvanced, GroupID: g.ID().AsSlice(), Epoch: g.Epoch().AsUint64()})
		return commitBytes, nil, nil
	}

	welcomeOpts := []group.CreateWelcomeOption{
		group.WithJoinerSecret(joinerSecret),
		group.WithPSKIDs(staged.PskIDs()),
		group.WithPSKSecret(staged.RawPskSecret()),
		group.WithStagedCommit(staged),
	}
	if infoOpts := commitPendingOptionsForCommit(opts); len(infoOpts) > 0 {
		welcomeOpts = append(welcomeOpts, group.WithGroupInfoOptions(infoOpts...))
	}
	welcomeObj, err := g.CreateWelcomeWithOpts(newMemberKPs, c.sigKey, welcomeOpts...)
	if err != nil {
		c.log(slog.LevelDebug, "creating welcome failed", "group", groupHex(g.ID().AsSlice()), "epoch", g.Epoch().AsUint64(), "error", err)
		return nil, nil, fmt.Errorf("creating welcome: %w", err)
	}
	if err := c.persistGroup(ctx, g, entry); err != nil {
		c.log(slog.LevelDebug, "persist after welcome failed", "group", groupHex(g.ID().AsSlice()), "epoch", g.Epoch().AsUint64(), "error", err)
		return nil, nil, err
	}
	for _, identity := range joinIdentities {
		c.emitEvent(GroupEvent{Type: EventMemberJoined, GroupID: g.ID().AsSlice(), Epoch: g.Epoch().AsUint64(), MemberIdentity: identity})
	}
	for _, identity := range removeIdentities {
		c.emitEvent(GroupEvent{Type: EventMemberRemoved, GroupID: g.ID().AsSlice(), Epoch: g.Epoch().AsUint64(), MemberIdentity: identity})
	}
	c.emitEvent(GroupEvent{Type: EventEpochAdvanced, GroupID: g.ID().AsSlice(), Epoch: g.Epoch().AsUint64()})
	welcomeMsg := framing.MLSMessage{Welcome: welcomeObj.Marshal()}
	return commitBytes, welcomeMsg.Marshal(), nil
}

func findMemberLeafIndexByIdentity(g *group.Group, memberIdentity []byte) (group.LeafNodeIndex, error) {
	for _, member := range g.GetMembers() {
		if bytes.Equal(credentialIdentityBytes(member.Credential), memberIdentity) {
			return member.LeafIndex, nil
		}
	}
	return 0, ErrMemberNotFound
}

func (c *Client) validateCredential(ctx context.Context, cred *credentials.Credential) error {
	if cred == nil {
		return nil
	}

	switch cred.Type() {
	case credentials.BasicCredential, credentials.X509Credential:
		if c.validator == nil {
			return nil
		}
		if err := c.validator.ValidateCredential(ctx, cred); err != nil {
			return fmt.Errorf("validating credential: %w", err)
		}
		return nil
	default:
		if c.credentialHandlers == nil {
			return ErrUnknownCredentialType
		}
		h := c.credentialHandlers.Get(cred.Type())
		if h == nil {
			return ErrUnknownCredentialType
		}
		raw := cred.Identity
		if err := h.Validate(ctx, raw); err != nil {
			return fmt.Errorf("validating custom credential type 0x%04x: %w", uint16(cred.Type()), err)
		}
		if _, err := h.Identity(raw); err != nil {
			return fmt.Errorf("extracting custom credential identity for type 0x%04x: %w", uint16(cred.Type()), err)
		}
		return nil
	}
}

func (c *Client) validateGroupMembers(ctx context.Context, g *group.Group) error {
	if g == nil {
		return nil
	}
	for _, member := range g.GetMembers() {
		if err := c.validateCredential(ctx, member.Credential); err != nil {
			return err
		}
	}
	return nil
}

type clientGroupSnapshot struct {
	epoch            uint64
	memberIdentities [][]byte
	extensions       []group.Extension
}

func (s *clientGroupSnapshot) Epoch() uint64 {
	if s == nil {
		return 0
	}
	return s.epoch
}

func (s *clientGroupSnapshot) MemberCount() int {
	if s == nil {
		return 0
	}
	return len(s.memberIdentities)
}

func (s *clientGroupSnapshot) MemberIdentities() [][]byte {
	if s == nil {
		return nil
	}
	out := make([][]byte, 0, len(s.memberIdentities))
	for _, identity := range s.memberIdentities {
		out = append(out, cloneBytes(identity))
	}
	return out
}

func (s *clientGroupSnapshot) Extensions() []group.Extension {
	if s == nil {
		return nil
	}
	out := make([]group.Extension, len(s.extensions))
	for i := range s.extensions {
		out[i] = group.Extension{Type: s.extensions[i].Type}
		out[i].Data = cloneBytes(s.extensions[i].Data)
	}
	return out
}

func newClientGroupSnapshot(g *group.Group) *clientGroupSnapshot {
	if g == nil {
		return nil
	}
	members := g.GetMembers()
	memberIdentities := make([][]byte, 0, len(members))
	for _, member := range members {
		memberIdentities = append(memberIdentities, credentialIdentityBytes(member.Credential))
	}

	gc := g.GroupContext()
	extensions := make([]group.Extension, 0)
	if gc != nil {
		extensions = make([]group.Extension, len(gc.Extensions))
		for i := range gc.Extensions {
			extensions[i] = group.Extension{Type: gc.Extensions[i].Type}
			extensions[i].Data = cloneBytes(gc.Extensions[i].Data)
		}
	}

	return &clientGroupSnapshot{
		epoch:            g.Epoch().AsUint64(),
		memberIdentities: memberIdentities,
		extensions:       extensions,
	}
}

func senderIdentityForLeaf(g *group.Group, sender group.LeafNodeIndex) []byte {
	if g == nil {
		return nil
	}
	member, ok := g.GetMember(sender)
	if !ok || member == nil {
		return nil
	}
	return credentialIdentityBytes(member.Credential)
}

func reviewableProposalFromProposal(g *group.Group, proposal *group.Proposal, senderIdentity []byte) ReviewableProposal {
	reviewable := ReviewableProposal{Sender: cloneBytes(senderIdentity)}
	if proposal == nil {
		return reviewable
	}
	reviewable.Type = proposal.Type

	if proposal.Type == group.ProposalTypeAdd && proposal.Add != nil && proposal.Add.KeyPackage != nil {
		identity := []byte(nil)
		if proposal.Add.KeyPackage.LeafNode != nil {
			identity = credentialIdentityBytes(proposal.Add.KeyPackage.LeafNode.Credential)
		}
		reviewable.Add = &AddProposalInfo{Identity: identity}
		reviewable.Add.KeyPackage = cloneBytes(proposal.Add.KeyPackage.Marshal())
	}
	if proposal.Type == group.ProposalTypeRemove && proposal.Remove != nil {
		reviewable.Remove = &RemoveProposalInfo{RemovedIndex: uint32(proposal.Remove.Removed)}
		if member, ok := g.GetMember(proposal.Remove.Removed); ok && member != nil {
			reviewable.Remove.Identity = credentialIdentityBytes(member.Credential)
		}
	}
	return reviewable
}

func (c *Client) reviewProposal(ctx context.Context, g *group.Group, proposal ReviewableProposal) error {
	if c.proposalPolicies == nil {
		return nil
	}
	snapshot := newClientGroupSnapshot(g)
	if err := c.proposalPolicies.ReviewProposal(ctx, snapshot, proposal); err != nil {
		return fmt.Errorf("reviewing proposal with policy hook: %w", err)
	}
	return nil
}

func (c *Client) reviewStoredProposals(ctx context.Context, g *group.Group) error {
	if c.proposalPolicies == nil {
		return nil
	}
	snapshot := newClientGroupSnapshot(g)
	for _, stored := range g.StoredProposals() {
		if stored.Proposal == nil {
			continue
		}
		reviewable := reviewableProposalFromProposal(g, stored.Proposal, senderIdentityForLeaf(g, stored.Sender))
		if err := c.proposalPolicies.ReviewProposal(ctx, snapshot, reviewable); err != nil {
			return fmt.Errorf("proposal policy rejected stored proposal: %w", err)
		}
	}
	return nil
}

func (c *Client) reviewableProposalFromPublicMessage(g *group.Group, pm *framing.PublicMessage) (ReviewableProposal, error) {
	if pm == nil {
		return ReviewableProposal{}, fmt.Errorf("public message is nil")
	}
	body, ok := pm.Content.Body.(framing.ProposalBody)
	if !ok {
		return ReviewableProposal{}, fmt.Errorf("public message is not a proposal")
	}
	proposal, err := group.UnmarshalProposal(body.Data)
	if err != nil {
		return ReviewableProposal{}, fmt.Errorf("unmarshaling proposal for policy review: %w", err)
	}
	senderIdentity := []byte(nil)
	if pm.Content.Sender.Type == framing.SenderTypeMember {
		senderIdentity = senderIdentityForLeaf(g, group.LeafNodeIndex(pm.Content.Sender.LeafIndex))
	}
	return reviewableProposalFromProposal(g, proposal, senderIdentity), nil
}

func (c *Client) checkOpen() error {
	if c == nil || c.closed {
		return ErrClientClosed
	}
	return nil
}
