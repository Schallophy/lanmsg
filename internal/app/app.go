// Package app holds the lanmsg business logic.
//
// The node keeps one shared log. Every record it writes goes into the log
// and reaches every other node; every record it receives is stored and
// replicated further.
//
// The layers below are:
//
//	discovery  finds other nodes over mDNS
//	transport  encrypted, framed connections to them
//	sync       the exchange that fills in the gaps in the log
//	log        writing records, applying tombstones
//	store      the database and the attachment bytes
package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"lanmsg/internal/clip"
	"lanmsg/internal/discovery"
	"lanmsg/internal/identity"
	"lanmsg/internal/log"
	"lanmsg/internal/secret"
	"lanmsg/internal/store"
	"lanmsg/internal/tailscale"
	"lanmsg/internal/transport"
)

// DefaultPort is the TCP port lanmsg listens on.
const DefaultPort = 51999

// Setting keys.
const (
	SettingSecretInvite = "secret.invite"
	// SettingSecretOld holds the invite codes of keys this node used before.
	// They are kept so that records written with them still read.
	SettingSecretOld   = "secret.old"
	SettingAutoCopy    = "clipboard.autoCopy"
	SettingNodeName    = "node.name"
	SettingNodeID      = "node.id"
	SettingIdentityKey = "identity.key"
)

// Errors returned by this package.
var (
	ErrNoSecret      = errors.New("app: 尚未设置共享密钥")
	ErrNotConnected  = errors.New("app: 未连接到该节点")
	ErrMessageTooBig = errors.New("app: 消息过大")
)

// PeerStatus describes a peer's connection state.
type PeerStatus string

// Peer statuses.
const (
	StatusOffline     PeerStatus = "offline"
	StatusPending     PeerStatus = "pending"
	StatusConnected   PeerStatus = "connected"
	StatusDenied      PeerStatus = "denied"
	StatusKeyMismatch PeerStatus = "key-mismatch"
	// StatusPairable means this node has no secret and the peer does, so the
	// peer can hand one over.
	StatusPairable PeerStatus = "pairable"
)

// PeerView is the GUI-facing view of a peer.
type PeerView struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Platform    string     `json:"platform"`
	Fingerprint string     `json:"fingerprint"`
	Status      PeerStatus `json:"status"`
	Address     string     `json:"address"`
	Approved    bool       `json:"approved"`
	LastSeen    int64      `json:"lastSeen"`
	// Records is how many records the peer announced. It decides which side
	// keeps its key when two logs meet.
	Records int `json:"records"`
}

// ApprovalDecision says how an inbound connection should be handled.
type ApprovalDecision int

// Approval decisions.
const (
	// ApprovalAsk waits for the user to answer in the GUI.
	ApprovalAsk ApprovalDecision = iota
	// ApprovalAllow accepts the connection straight away.
	ApprovalAllow
	// ApprovalDeny rejects the connection.
	ApprovalDeny
)

// MessageView is the GUI-facing view of a record in the log.
type MessageView struct {
	ID        string     `json:"id"`
	Origin    string     `json:"origin"`
	Author    string     `json:"author"`
	AuthorKey string     `json:"authorKey"`
	Kind      string     `json:"kind"`
	Body      string     `json:"body"`
	ReplyTo   string     `json:"replyTo,omitempty"`
	At        int64      `json:"at"`
	Deleted   bool       `json:"deleted"`
	Files     []FileView `json:"files"`
	// Synced counts how many nodes hold this record.
	Synced int `json:"synced"`
}

// FileView is the GUI-facing view of an attachment.
type FileView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	MIME     string `json:"mime"`
	Size     int64  `json:"size"`
	Path     string `json:"path"`
	ImageURL string `json:"imageUrl,omitempty"`
}

// Event is something the GUI may want to react to.
type Event struct {
	Type    string       `json:"type"`
	PeerID  string       `json:"peerId,omitempty"`
	Message *MessageView `json:"message,omitempty"`
	Text    string       `json:"text,omitempty"`
	// Gone names the records an EventDeleted took away. It is a range
	// because one tombstone can cover a run of them.
	Gone *GoneRange `json:"gone,omitempty"`
}

// GoneRange is a run of records from one node that no longer exist.
type GoneRange struct {
	Origin string `json:"origin"`
	From   uint64 `json:"from"`
	To     uint64 `json:"to"`
}

// Event types.
const (
	EventMessage   = "message"
	EventPeer      = "peer"
	EventNotice    = "notice"
	EventApproval  = "approval"
	EventConnected = "connected"
	EventPair      = "pair"
	// EventDeleted says that a record's content is gone. It carries the
	// record's id so the window can drop the row: a deleted message leaves
	// nothing behind.
	EventDeleted = "deleted"
)

// Options configures a new App.
type Options struct {
	Store *store.Store
	// Port is the TCP port to listen on. Zero picks DefaultPort or a free one.
	Port int
	// TailscalePeers lists the online machines on the tailnet. Nil means
	// the real `tailscale status`; a test passes a stub so it does not
	// depend on Tailscale being installed or running.
	TailscalePeers func(ctx context.Context) []tailscale.Peer
	// TailscalePort is the port to dial a tailnet peer on. Zero means the
	// port this node listens on, which is right when every node uses the
	// default. It exists so a test on one machine can point at a listener
	// on another port.
	TailscalePort int
	// NoDiscovery turns off mDNS and broadcast.
	//
	// It exists for testing: two nodes on one machine find each other over
	// the loopback broadcast, so a test of the tailnet path has to stop
	// them from doing that. It is also the way to run a node on a network
	// where announcing is unwanted.
	NoDiscovery bool
}

// App is the lanmsg service.
type App struct {
	store *store.Store
	log   *log.Service
	id    *identity.Identity

	mu       sync.RWMutex
	peers    map[string]*peerState
	sessions map[string]*transport.Session
	// outbox holds each session's outgoing queue. Records are sent one at a
	// time per peer, so that a burst of images does not hold a copy of all
	// of them in memory at once.
	outbox map[string]*sender
	// dialing holds the peers with a connection attempt in flight.
	dialing map[string]bool
	// pairing holds the peers with a pairing attempt in flight.
	pairing map[string]bool
	// secret is the current shared secret.
	secret *secret.Secret
	// oldSecrets are keys this node used before, newest first. They are only
	// used to read.
	oldSecrets []*secret.Secret
	// tailscalePeers lists the tailnet, or nil for the real one.
	tailscalePeers func(ctx context.Context) []tailscale.Peer
	// tailscalePort is the port to dial tailnet peers on, or zero for this
	// node's own port.
	tailscalePort int
	// noDiscovery turns off mDNS and broadcast.
	noDiscovery bool
	// wantPort is the port the caller asked for, or zero.
	wantPort int
	// port is the TCP port in use.
	port int
	// name is this node's display name.
	name string

	// pendingMu guards pending.
	pendingMu sync.Mutex
	pending   map[string]chan bool

	// approvalSink is called when an unknown node wants to connect.
	approvalSink func(PeerView) ApprovalDecision
	// pairSink is called when a node asks to pair.
	pairSink func(PairRequest) bool

	// copyText and copyImage put content on the system clipboard. They are
	// fields so that a test can watch what a received record does.
	copyText  func(context.Context, string) error
	copyImage func(context.Context, string) error

	disc *discovery.Discoverer
	ctx  context.Context
	// cancel stops the node.
	cancel context.CancelFunc

	events chan Event
}

// peerState tracks one peer's connection state.
type peerState struct {
	view    PeerView
	address string
}

// PairRequest is a request to pair with this node.
type PairRequest struct {
	// NodeID is the node that wants to pair.
	NodeID string
	// Name is its display name.
	Name string
	// Fingerprint is its public key fingerprint.
	Fingerprint string
}

// New creates an App.
func New(opts Options) (*App, error) {
	if opts.Store == nil {
		return nil, errors.New("app: store is required")
	}
	ctx, cancel := context.WithCancel(context.Background())
	a := &App{
		store:          opts.Store,
		peers:          map[string]*peerState{},
		sessions:       map[string]*transport.Session{},
		outbox:         map[string]*sender{},
		dialing:        map[string]bool{},
		pairing:        map[string]bool{},
		pending:        map[string]chan bool{},
		ctx:            ctx,
		cancel:         cancel,
		events:         make(chan Event, 256),
		tailscalePeers: opts.TailscalePeers,
		tailscalePort:  opts.TailscalePort,
		noDiscovery:    opts.NoDiscovery,
		wantPort:       opts.Port,
		copyText:       clip.WriteText,
		copyImage:      clip.WriteImage,
	}
	return a, nil
}

// Events returns the channel on which state changes are published.
func (a *App) Events() <-chan Event { return a.events }

// Identity returns this node's id and name.
func (a *App) Identity() (id, name string) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.id.NodeID, a.name
}

// SetName changes this node's display name.
func (a *App) SetName(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	a.mu.Lock()
	a.name = name
	a.mu.Unlock()
	a.store.SetSetting(a.ctx, SettingNodeName, name)
}

// SetApprovalHandler installs the callback used to decide about inbound
// connections.
func (a *App) SetApprovalHandler(fn func(PeerView) ApprovalDecision) {
	a.pendingMu.Lock()
	a.approvalSink = fn
	a.pendingMu.Unlock()
}

// SetPairHandler installs the callback used to decide about pairing requests.
func (a *App) SetPairHandler(fn func(PairRequest) bool) {
	a.pendingMu.Lock()
	a.pairSink = fn
	a.pendingMu.Unlock()
}

// ResolveApproval answers a pending connection request.
func (a *App) ResolveApproval(peerID string, allow bool) {
	a.pendingMu.Lock()
	ch, ok := a.pending[peerID]
	if ok {
		delete(a.pending, peerID)
	}
	a.pendingMu.Unlock()
	if !ok {
		return
	}
	select {
	case ch <- allow:
	default:
	}
}

// Start brings the node online.
func (a *App) Start(ctx context.Context) error {
	tuneMemory()
	a.ctx, a.cancel = context.WithCancel(ctx)
	if err := a.loadIdentity(); err != nil {
		return err
	}
	if err := a.loadSecret(); err != nil {
		return err
	}
	if err := a.rebuildLog(); err != nil {
		return err
	}
	if err := clip.Init(); err != nil {
		fmt.Fprintf(os.Stderr, "lanmsg: clipboard unavailable: %v\n", err)
	}
	if err := a.listen(); err != nil {
		return err
	}
	if !a.noDiscovery {
		if err := a.startDiscovery(); err != nil {
			return err
		}
	}
	// The tailnet is a separate discovery source: mDNS and broadcast cannot
	// reach it, because a Tailscale interface is a /32 point-to-point link
	// with no broadcast address.
	a.startTailscaleDiscovery(a.ctx)
	go a.connectLoop()
	return nil
}

// rebuildLog creates the log service from the stored identity and secret.
func (a *App) rebuildLog() error {
	id, err := a.loadOrCreateIdentity()
	if err != nil {
		return err
	}
	a.id = id

	var secretBytes []byte
	a.mu.RLock()
	if a.secret != nil {
		secretBytes = a.secret.Bytes()
	}
	var oldBytes [][]byte
	for _, k := range a.oldSecrets {
		oldBytes = append(oldBytes, k.Bytes())
	}
	a.mu.RUnlock()

	return a.openLog(id, secretBytes, oldBytes)
}

// openLog builds the log service and wires it to the app.
//
// Everything that creates a log goes through here, so the tombstone handler
// is never missed: without it a deletion is written locally and never told
// to anyone else.
func (a *App) openLog(id *identity.Identity, secretBytes []byte, oldBytes [][]byte) error {
	svc, err := log.New(log.Options{
		Store:      a.store,
		Identity:   id,
		Secret:     secretBytes,
		OldSecrets: oldBytes,
	})
	if err != nil {
		return err
	}
	// A tombstone is written a moment after the deletion, possibly merged
	// with others. It still has to reach the other nodes.
	svc.OnTombstone(a.afterWrite)
	a.log = svc
	return nil
}

// loadOrCreateIdentity reads this node's identity, creating it the first
// time.
func (a *App) loadOrCreateIdentity() (*identity.Identity, error) {
	encoded, err := a.store.GetSetting(a.ctx, SettingIdentityKey)
	if err != nil {
		return nil, err
	}
	if encoded != "" {
		raw, err := hex.DecodeString(encoded)
		if err == nil && len(raw) > 0 {
			id, err := identity.NewFromKey(a.nodeIDFromStore(), raw)
			if err == nil {
				return id, nil
			}
		}
	}
	id, err := identity.New()
	if err != nil {
		return nil, err
	}
	if err := a.store.SetSetting(a.ctx, SettingNodeID, id.NodeID); err != nil {
		return nil, err
	}
	if err := a.store.SetSetting(a.ctx, SettingIdentityKey, hex.EncodeToString(id.Private())); err != nil {
		return nil, err
	}
	return id, nil
}

// nodeIDFromStore returns the stored node id.
func (a *App) nodeIDFromStore() string {
	id, err := a.store.GetSetting(a.ctx, SettingNodeID)
	if err != nil || id == "" {
		return newNodeID()
	}
	return id
}

// loadIdentity restores the node id and name from the store.
func (a *App) loadIdentity() error {
	ctx := a.ctx
	if name, err := a.store.GetSetting(ctx, SettingNodeName); err == nil && name != "" {
		a.mu.Lock()
		a.name = name
		a.mu.Unlock()
	}
	if a.name == "" {
		a.name = defaultNodeName()
	}
	return nil
}

// loadSecret restores the shared secret from the store.
// loadSecret reads the shared secret, creating one on first run.
//
// The secret is not something the user manages. It exists so that records
// are encrypted on the wire and so that a node which is not part of this log
// cannot join it; both of those are properties of the log, not settings a
// person should have to think about. A node that starts for the first time
// makes one, and every node it lets in receives the same one.
func (a *App) loadSecret() error {
	invite, err := a.store.GetSetting(a.ctx, SettingSecretInvite)
	if err != nil {
		return err
	}

	old, err := a.loadOldSecrets()
	if err != nil {
		return err
	}

	if invite != "" {
		sec, err := secret.ParseInviteCode(invite)
		if err != nil {
			return fmt.Errorf("app: 读取密钥失败: %w", err)
		}
		a.mu.Lock()
		a.secret = sec
		a.oldSecrets = old
		a.mu.Unlock()
		return nil
	}

	// First run: make one and keep it.
	sec, err := secret.New()
	if err != nil {
		return err
	}
	a.mu.Lock()
	a.secret = sec
	a.mu.Unlock()
	return a.store.SetSetting(a.ctx, SettingSecretInvite, sec.InviteCode())
}

// loadOldSecrets reads the keys this node used before.
func (a *App) loadOldSecrets() ([]*secret.Secret, error) {
	raw, err := a.store.GetSetting(a.ctx, SettingSecretOld)
	if err != nil {
		return nil, err
	}
	if raw == "" {
		return nil, nil
	}
	var out []*secret.Secret
	for _, code := range strings.Split(raw, ",") {
		code = strings.TrimSpace(code)
		if code == "" {
			continue
		}
		sec, err := secret.ParseInviteCode(code)
		if err != nil {
			// A stored key that no longer parses is skipped rather than
			// fatal: it only costs the ability to read records written with
			// it, which is better than refusing to start.
			continue
		}
		out = append(out, sec)
	}
	return out, nil
}

// saveOldSecrets writes the historical keys.
func (a *App) saveOldSecrets(keys []*secret.Secret) error {
	codes := make([]string, 0, len(keys))
	for _, k := range keys {
		codes = append(codes, k.InviteCode())
	}
	return a.store.SetSetting(a.ctx, SettingSecretOld, strings.Join(codes, ","))
}

// HasSecret reports whether a shared secret is configured.
func (a *App) HasSecret() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.secret != nil
}

// Fingerprint returns the fingerprint of the shared secret, or "" if unset.
func (a *App) Fingerprint() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.secret == nil {
		return ""
	}
	return a.secret.Fingerprint()
}

// PublicFingerprint returns this node's own key fingerprint.
func (a *App) PublicFingerprint() string {
	if a.id == nil {
		return ""
	}
	return identity.Fingerprint(a.id.Public)
}

// InviteCode returns the invite code that another node needs in order to
// share this node's secret.
func (a *App) InviteCode() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.secret == nil {
		return ""
	}
	return a.secret.InviteCode()
}

// SetInviteCode configures the shared secret from an invite code.
func (a *App) SetInviteCode(code string) error {
	sec, err := secret.ParseInviteCode(code)
	if err != nil {
		return fmt.Errorf("app: 密钥格式错误: %w", err)
	}
	if err := a.setSecret(sec); err != nil {
		return err
	}
	return a.rebuildLog()
}

// setSecret installs a shared secret and tells discovery about it.
//
// The fingerprint other nodes read comes from the announcement, so it has to
// change with the secret. A node that generated a key but kept announcing no
// fingerprint looked, to everyone else, like a node that could not pair.
func (a *App) setSecret(sec *secret.Secret) error {
	a.mu.Lock()
	prev := a.secret
	if prev != nil && prev.InviteCode() == sec.InviteCode() {
		// The same key: nothing changes, and it must not be filed as an old
		// one or the history grows on every reconnect.
		a.mu.Unlock()
		return nil
	}
	// The key being replaced still has to open the records written with it,
	// so it joins the history rather than being dropped.
	if prev != nil {
		a.oldSecrets = append([]*secret.Secret{prev}, a.oldSecrets...)
	}
	a.secret = sec
	old := append([]*secret.Secret(nil), a.oldSecrets...)
	disc := a.disc
	a.mu.Unlock()

	if err := a.store.SetSetting(a.ctx, SettingSecretInvite, sec.InviteCode()); err != nil {
		return err
	}
	if err := a.saveOldSecrets(old); err != nil {
		return err
	}
	if disc != nil {
		disc.SetFingerprint(sec.Fingerprint())
	}
	return nil
}

// GenerateInviteCode creates a new random secret, stores it and returns its
// invite code.
func (a *App) GenerateInviteCode() (string, error) {
	sec, err := secret.New()
	if err != nil {
		return "", err
	}
	if err := a.setSecret(sec); err != nil {
		return "", err
	}
	if err := a.rebuildLog(); err != nil {
		return "", err
	}
	return sec.InviteCode(), nil
}

// listen opens the TCP listener.
func (a *App) listen() error {
	// A caller that names a port gets it; otherwise try the default and fall
	// back to a free one, so that two nodes on one machine both work.
	port := a.wantPort
	if port == 0 {
		port = DefaultPort
	}
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil && a.wantPort == 0 {
		ln, err = net.Listen("tcp", ":0")
	}
	if err != nil {
		return fmt.Errorf("app: listen on %d: %w", port, err)
	}
	addr := ln.Addr().(*net.TCPAddr)
	a.mu.Lock()
	a.port = addr.Port
	a.mu.Unlock()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go a.handleInbound(conn)
		}
	}()
	return nil
}

// Port returns the TCP port in use.
func (a *App) Port() int {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.port
}

// startDiscovery advertises this node and starts browsing.
func (a *App) startDiscovery() error {
	a.mu.RLock()
	id, name, port := a.nodeID(), a.name, a.port
	fp := ""
	if a.secret != nil {
		fp = a.secret.Fingerprint()
	}
	a.mu.RUnlock()

	disc, err := discovery.New(id, name, runtime.GOOS, fp, port, int(1))
	if err == nil {
		disc.SetRecordCount(a.recordCount())
	}
	if err != nil {
		return fmt.Errorf("app: discovery: %w", err)
	}
	a.disc = disc
	disc.Browse(a.ctx, func(p discovery.Peer, appeared bool) {
		a.onPeerDiscovered(p)
	})
	return nil
}

// nodeID returns this node's id.
func (a *App) nodeID() string {
	if a.id == nil {
		return ""
	}
	return a.id.NodeID
}

// onPeerDiscovered records a discovered peer and tries to connect.
func (a *App) onPeerDiscovered(p discovery.Peer) {
	if p.ID == a.nodeID() {
		return
	}
	// Read the secret state before taking the lock: HasSecret takes the read
	// lock itself, and sync.RWMutex is not reentrant, so calling it inside
	// the write lock below would deadlock.
	hasSecret := a.HasSecret()

	a.mu.Lock()
	state, ok := a.peers[p.ID]
	if !ok {
		state = &peerState{}
		a.peers[p.ID] = state
	}
	state.address = p.Address()
	status := StatusOffline
	// A node with no secret cannot connect to anyone; the one thing it can
	// do is ask a node that has one to hand it over.
	if !hasSecret && p.Fingerprint != "" {
		status = StatusPairable
	}
	state.view = PeerView{
		ID:          p.ID,
		Name:        p.Name,
		Platform:    p.Platform,
		Fingerprint: p.Fingerprint,
		Status:      status,
		Address:     p.Address(),
		LastSeen:    time.Now().UnixMilli(),
		Records:     p.Records,
	}
	if _, connected := a.sessions[p.ID]; connected {
		state.view.Status = StatusConnected
	}
	a.mu.Unlock()

	a.store.UpsertNode(a.ctx, store.Node{
		ID:          p.ID,
		Name:        p.Name,
		Fingerprint: p.Fingerprint,
		LastSeen:    time.Now().UnixMilli(),
	})
	a.emit(Event{Type: EventPeer, PeerID: p.ID})
}

// emit publishes an event, dropping it if nobody is listening.
func (a *App) emit(ev Event) {
	select {
	case a.events <- ev:
	default:
	}
}

// Close shuts the node down.
func (a *App) Close() error {
	// A deletion made in the last moment is still waiting to be written.
	if a.log != nil {
		a.log.FlushDeletes(context.Background())
	}
	if a.cancel != nil {
		a.cancel()
	}
	if a.disc != nil {
		a.disc.Close()
	}
	a.mu.Lock()
	for _, s := range a.sessions {
		s.Close()
	}
	a.sessions = map[string]*transport.Session{}
	a.mu.Unlock()
	return nil
}

// AutoCopyEnabled reports whether received messages are copied to the
// system clipboard automatically.
func (a *App) AutoCopyEnabled() bool {
	v, err := a.store.GetSetting(a.ctx, SettingAutoCopy)
	return err == nil && v == "1"
}

// SetAutoCopyEnabled turns automatic clipboard copying on or off.
func (a *App) SetAutoCopyEnabled(on bool) error {
	v := "0"
	if on {
		v = "1"
	}
	return a.store.SetSetting(a.ctx, SettingAutoCopy, v)
}

// DataDir returns the directory where the log lives.
func (a *App) DataDir() string { return a.store.Root() }

// newNodeID creates a random node identifier.
func newNodeID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// defaultNodeName guesses a friendly name for this machine.
//
// On macOS the computer name is the one the user set in System Settings,
// and it may contain non-ASCII characters. The hostname is a different,
// ASCII-only name: macOS rewrites "Schallophy的MacBook" into
// "SchallophydeMacBook" there, so the hostname is not what to show.
func defaultNodeName() string {
	if name := computerName(); name != "" {
		return name
	}
	host, err := os.Hostname()
	if err != nil || host == "" {
		return "lanmsg"
	}
	return host
}
