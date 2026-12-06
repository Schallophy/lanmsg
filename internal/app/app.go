// Package app holds the lanmsg business logic.
//
// It owns the node identity, the shared secret, the peer list, the
// conversations, and the wiring between discovery, transport, the store and
// the clipboard. The GUI layer talks to this package and nothing else.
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
	"lanmsg/internal/protocol"
	"lanmsg/internal/secret"
	"lanmsg/internal/store"
	"lanmsg/internal/transport"
)

// DefaultPort is the TCP port lanmsg listens on.
const DefaultPort = 51999

// Setting keys.
const (
	SettingSecretInvite = "secret.invite"
	SettingAutoCopy     = "clipboard.autoCopy"
	SettingNodeName     = "node.name"
	SettingNodeID       = "node.id"
)

// Errors returned by this package.
var (
	ErrNoSecret      = errors.New("app: 尚未设置共享密钥")
	ErrPeerDenied    = errors.New("app: 对方拒绝了连接")
	ErrKeyMismatch   = errors.New("app: 密钥不匹配")
	ErrNotConnected  = errors.New("app: 未连接到该节点")
	ErrMessageTooBig = errors.New("app: 消息超出大小限制")
)

// MaxFileSize is the largest file that may be transferred.
const MaxFileSize = 200 << 20 // 200 MiB

// PeerStatus describes a peer's connection state.
type PeerStatus string

// Peer statuses.
const (
	StatusOffline     PeerStatus = "offline"
	StatusPending     PeerStatus = "pending"
	StatusConnected   PeerStatus = "connected"
	StatusDenied      PeerStatus = "denied"
	StatusKeyMismatch PeerStatus = "key-mismatch"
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
}

// MessageView is the GUI-facing view of a message.
type MessageView struct {
	ID        string     `json:"id"`
	PeerID    string     `json:"peerId"`
	Direction string     `json:"direction"`
	Kind      string     `json:"kind"`
	Body      string     `json:"body"`
	SentAt    int64      `json:"sentAt"`
	CreatedAt int64      `json:"createdAt"`
	Files     []FileView `json:"files"`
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

// Options configures a new App.
type Options struct {
	Store *store.Store
	// DataDir is where attachments are stored; defaults to the store's root.
	DataDir string
	// Port is the TCP port to listen on. Zero picks DefaultPort or a free one.
	Port int
}

// App is the lanmsg service.
type App struct {
	store  *store.Store
	sec    *secret.Secret
	nodeID string
	name   string
	port   int

	mu       sync.RWMutex
	peers    map[string]*peerState
	sessions map[string]*transport.Session
	// dialing holds the peers with a connection attempt in flight, so that
	// the retry loop does not open a second connection while the first is
	// still waiting for the peer's user to approve.
	dialing map[string]bool

	// fileMu guards fileWriters.
	fileMu sync.Mutex
	// fileWriters holds the inbound file transfers in flight, keyed by
	// peer id and attachment id.
	fileWriters map[string]*fileWriter

	disc   *discovery.Discoverer
	ctx    context.Context
	cancel context.CancelFunc

	// pendingApprovals holds inbound connections waiting for the user.
	pendingMu    sync.Mutex
	pending      map[string]chan bool
	approvalSink func(PeerView) ApprovalDecision

	events chan Event
}

// peerState tracks one peer's connection state.
type peerState struct {
	view    PeerView
	peer    discovery.Peer
	address string
}

// Event is something the GUI may want to react to.
type Event struct {
	Type    string       `json:"type"`
	PeerID  string       `json:"peerId,omitempty"`
	Message *MessageView `json:"message,omitempty"`
	Text    string       `json:"text,omitempty"`
}

// Event types.
const (
	EventMessage   = "message"
	EventPeer      = "peer"
	EventNotice    = "notice"
	EventApproval  = "approval"
	EventConnected = "connected"
)

// New creates an App.
func New(opts Options) (*App, error) {
	if opts.Store == nil {
		return nil, errors.New("app: store is required")
	}
	ctx, cancel := context.WithCancel(context.Background())
	a := &App{
		store:    opts.Store,
		nodeID:   newNodeID(),
		name:     defaultNodeName(),
		peers:    map[string]*peerState{},
		sessions: map[string]*transport.Session{},
		dialing:  map[string]bool{},
		pending:  map[string]chan bool{},

		fileWriters: map[string]*fileWriter{},
		ctx:         ctx,
		cancel:      cancel,
		events:      make(chan Event, 256),
	}
	// The clipboard is ready before the GUI can ask for it.
	if err := clip.Init(); err != nil {
		// A missing clipboard must not stop the node from working.
		fmt.Fprintf(os.Stderr, "lanmsg: clipboard unavailable: %v\n", err)
	}
	return a, nil
}

// newNodeID creates a random node identifier.
func newNodeID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// defaultNodeName guesses a friendly name for this machine.
//
// On macOS the computer name is the one the user set in
// System Settings, and it may contain non-ASCII characters. The hostname is
// a different, ASCII-only name: macOS rewrites "Schallophy的MacBook" into
// "SchallophydeMacBook" there, so the hostname is not what to show.
func defaultNodeName() string {
	if name := computerName(); name != "" {
		return name
	}
	host, err := os.Hostname()
	if err != nil {
		return "lanmsg"
	}
	if host == "" {
		return "lanmsg"
	}
	return host
}

// Events returns the channel on which state changes are published.
func (a *App) Events() <-chan Event { return a.events }

// Identity returns this node's id and name.
func (a *App) Identity() (id, name string) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.nodeID, a.name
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

// SetApprovalHandler installs the callback used to decide about inbound
// connections.
//
// The callback may return ApprovalAsk, in which case the connection waits
// for the user until ResolveApproval is called.
func (a *App) SetApprovalHandler(fn func(PeerView) ApprovalDecision) {
	a.pendingMu.Lock()
	a.approvalSink = fn
	a.pendingMu.Unlock()
}

// ResolveApproval answers a pending connection request.
//
// The channel is buffered, so an answer that arrives before the handler
// starts waiting is not lost.
func (a *App) ResolveApproval(peerID string, allow bool) {
	a.pendingMu.Lock()
	ch, ok := a.pending[peerID]
	if ok {
		// Remove the entry now: nothing will read it again, and the map
		// must not grow with every peer that ever connected.
		delete(a.pending, peerID)
	}
	a.pendingMu.Unlock()
	if !ok {
		return
	}
	if allow {
		// Remember the peer so that it is not asked about again.
		a.store.SetPeerApproved(a.ctx, peerID, true)
	}
	select {
	case ch <- allow:
	default:
	}
}

// Start brings the node online: it loads the secret, opens the listener,
// starts advertising over mDNS and starts browsing for peers.
//
// The context is fixed at construction and never replaced: a.ctx is read
// without a lock from many places, so reassigning it would be a data race.
// The passed context is not used for the node's lifetime; use Close to stop
// it.
func (a *App) Start(ctx context.Context) error {
	_ = ctx
	if err := a.loadIdentity(); err != nil {
		return err
	}
	if err := a.loadSecret(); err != nil {
		return err
	}
	if err := a.listen(); err != nil {
		return err
	}
	if err := a.startDiscovery(); err != nil {
		return err
	}
	go a.connectLoop()
	return nil
}

// loadIdentity restores the node id and name from the store.
func (a *App) loadIdentity() error {
	ctx := a.ctx
	if id, err := a.store.GetSetting(ctx, SettingNodeID); err == nil && id != "" {
		a.mu.Lock()
		a.nodeID = id
		a.mu.Unlock()
	}
	if name, err := a.store.GetSetting(ctx, SettingNodeName); err == nil && name != "" {
		a.mu.Lock()
		a.name = name
		a.mu.Unlock()
	}
	return a.store.SetSetting(ctx, SettingNodeID, a.nodeID)
}

// loadSecret restores the shared secret from the store.
func (a *App) loadSecret() error {
	invite, err := a.store.GetSetting(a.ctx, SettingSecretInvite)
	if err != nil {
		return err
	}
	if invite == "" {
		return nil
	}
	sec, err := secret.ParseInviteCode(invite)
	if err != nil {
		return fmt.Errorf("app: 读取密钥失败: %w", err)
	}
	a.mu.Lock()
	a.sec = sec
	a.mu.Unlock()
	return nil
}

// HasSecret reports whether a shared secret is configured.
func (a *App) HasSecret() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.sec != nil
}

// Fingerprint returns the fingerprint of the shared secret, or "" if unset.
func (a *App) Fingerprint() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.sec == nil {
		return ""
	}
	return a.sec.Fingerprint()
}

// InviteCode returns the invite code that another node needs in order to
// share this node's secret. It returns "" when no secret is set.
func (a *App) InviteCode() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.sec == nil {
		return ""
	}
	return a.sec.InviteCode()
}

// SetInviteCode configures the shared secret from an invite code.
func (a *App) SetInviteCode(code string) error {
	sec, err := secret.ParseInviteCode(code)
	if err != nil {
		return fmt.Errorf("app: 密钥格式错误: %w", err)
	}
	a.mu.Lock()
	a.sec = sec
	a.mu.Unlock()
	if err := a.store.SetSetting(a.ctx, SettingSecretInvite, sec.InviteCode()); err != nil {
		return err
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
	a.mu.Lock()
	a.sec = sec
	a.mu.Unlock()
	if err := a.store.SetSetting(a.ctx, SettingSecretInvite, sec.InviteCode()); err != nil {
		return "", err
	}
	return sec.InviteCode(), nil
}

// listen opens the TCP listener.
func (a *App) listen() error {
	port := DefaultPort
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		// The preferred port may be taken; fall back to any free port.
		ln, err = net.Listen("tcp", ":0")
		if err != nil {
			return fmt.Errorf("app: listen: %w", err)
		}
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
	id, name, port := a.nodeID, a.name, a.port
	fp := ""
	if a.sec != nil {
		fp = a.sec.Fingerprint()
	}
	a.mu.RUnlock()

	disc, err := discovery.New(id, name, runtime.GOOS, fp, port, int(protocol.Version))
	if err != nil {
		return fmt.Errorf("app: discovery: %w", err)
	}
	a.disc = disc
	disc.Browse(a.ctx, func(p discovery.Peer, appeared bool) {
		a.onPeerDiscovered(p)
	})
	return nil
}

// onPeerDiscovered records a discovered peer and tries to connect.
func (a *App) onPeerDiscovered(p discovery.Peer) {
	if p.ID == a.nodeID {
		return
	}
	a.mu.Lock()
	state, ok := a.peers[p.ID]
	if !ok {
		state = &peerState{}
		a.peers[p.ID] = state
	}
	state.peer = p
	state.address = p.Address()
	state.view = PeerView{
		ID:          p.ID,
		Name:        p.Name,
		Platform:    p.Platform,
		Fingerprint: p.Fingerprint,
		Status:      StatusOffline,
		Address:     p.Address(),
		LastSeen:    time.Now().UnixMilli(),
	}
	if s, ok := a.sessions[p.ID]; ok {
		state.view.Status = StatusConnected
		_ = s
	}
	view := state.view
	a.mu.Unlock()

	a.store.UpsertPeer(a.ctx, store.Peer{
		ID:          p.ID,
		Name:        p.Name,
		Platform:    p.Platform,
		Fingerprint: p.Fingerprint,
		LastSeen:    time.Now().UnixMilli(),
	})
	a.emit(Event{Type: EventPeer, PeerID: p.ID})
	_ = view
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

// DataDir returns the directory where attachments are stored.
func (a *App) DataDir() string {
	if a.store == nil {
		return ""
	}
	return a.store.Root()
}
