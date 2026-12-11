// Command lanmsg-node is a headless lanmsg node used for testing.
//
// It runs the same discovery, transport, log and store code as the GUI, but
// without a window, and it prints what it sees. Running two of these on one
// machine exercises real mDNS discovery and the real handshake.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"lanmsg/internal/app"
	"lanmsg/internal/record"
	"lanmsg/internal/store"
	"lanmsg/internal/tailscale"
)

func main() {
	dataDir := flag.String("data", "", "data directory")
	invite := flag.String("invite", "", "invite code to adopt")
	generate := flag.Bool("generate-invite", false, "generate a new invite code and print it")
	name := flag.String("name", "", "display name")
	port := flag.Int("port", 0, "TCP port to listen on (0 picks one)")
	tsPort := flag.Int("tailscale-port", 0, "port to dial tailnet peers on (0 uses -port)")
	tsHost := flag.String("tailscale-host", "", "pretend the tailnet lists this address, for testing")
	tsName := flag.String("tailscale-name", "tailnet-peer", "name to report for -tailscale-host")
	denyApprovals := flag.Bool("deny-approvals", false, "refuse incoming connections instead of accepting them")
	noDiscovery := flag.Bool("no-discovery", false, "do not announce over mDNS or broadcast")
	timeout := flag.Duration("timeout", 30*time.Second, "how long to run")
	flag.Parse()

	log.SetFlags(0)

	dir := *dataDir
	if dir == "" {
		var err error
		dir, err = store.DataDir()
		if err != nil {
			log.Fatal(err)
		}
	}

	st, err := store.OpenAt(dir)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	defer st.Close()

	opts := app.Options{Store: st, Port: *port, TailscalePort: *tsPort, NoDiscovery: *noDiscovery}
	if *tsHost != "" {
		// A stub tailnet for testing on one machine: the real one needs a
		// second machine that is actually on a tailnet.
		host := *tsHost
		name := *tsName
		opts.TailscalePeers = func(context.Context) []tailscale.Peer {
			return []tailscale.Peer{{IP: host, Host: name, Online: true}}
		}
	}
	core, err := app.New(opts)
	if err != nil {
		log.Fatalf("new app: %v", err)
	}
	defer core.Close()

	if *generate {
		code, err := core.GenerateInviteCode()
		if err != nil {
			log.Fatalf("generate invite: %v", err)
		}
		fmt.Println(code)
		return
	}
	if *invite != "" {
		if err := core.SetInviteCode(*invite); err != nil {
			log.Fatalf("set invite: %v", err)
		}
	}
	if *name != "" {
		core.SetName(*name)
	}

	// Accept every peer: this harness has no user to ask. With
	// -deny-approvals it refuses instead, which is how the "a probe must
	// not ask the user" behaviour is checked.
	if *denyApprovals {
		core.SetApprovalHandler(func(view app.PeerView) app.ApprovalDecision {
			fmt.Printf("DENY %s %s\n", view.ID, view.Name)
			return app.ApprovalDeny
		})
	} else {
		core.SetApprovalHandler(func(view app.PeerView) app.ApprovalDecision {
			fmt.Printf("APPROVE %s %s\n", view.ID, view.Name)
			return app.ApprovalAllow
		})
	}

	if err := core.Start(context.Background()); err != nil {
		log.Fatalf("start: %v", err)
	}

	id, nodeName := core.Identity()
	fmt.Printf("STARTED id=%s name=%s port=%d\n", id, nodeName, core.Port())

	go func() {
		for ev := range core.Events() {
			switch ev.Type {
			case app.EventMessage:
				if ev.Message != nil {
					fmt.Printf("MESSAGE from=%s kind=%s body=%q\n",
						ev.Message.Origin, ev.Message.Kind, ev.Message.Body)
				}
			case app.EventConnected:
				fmt.Printf("CONNECTED %s\n", ev.PeerID)
			case app.EventPeer:
				fmt.Printf("PEER %s\n", ev.PeerID)
			}
		}
	}()

	// A write request arrives on stdin so that the harness can drive the log.
	go func() {
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			// "connect <addr>" dials a node by address, for when mDNS does
			// not work.
			if kind, rest, ok := strings.Cut(line, " "); ok && kind == "connect" {
				addr := strings.TrimSpace(rest)
				var err error
				if core.HasSecret() {
					err = core.ConnectTo(addr)
				} else {
					err = core.ConnectToPair(addr)
				}
				if err != nil {
					fmt.Printf("CONNECT-ERROR %v\n", err)
				} else {
					fmt.Printf("CONNECTED-TO %s\n", addr)
				}
				continue
			}
			// "cap" prints what the log costs.
			if line == "cap" {
				c, err := core.Capacity()
				if err != nil {
					fmt.Printf("SEND-ERROR %v\n", err)
					continue
				}
				fmt.Printf("CAP records=%d attachments=%d attachmentBytes=%d orphans=%d orphanBytes=%d total=%d\n",
					c.Records, c.Attachments, c.AttachmentBytes, c.Orphans, c.OrphanBytes, c.TotalBytes)
				continue
			}
			// "img <path>" sends an image, "file <path>" a file, "del <id>"
			// deletes a record. Anything else is a text message.
			if kind, rest, ok := strings.Cut(line, " "); ok {
				arg := strings.TrimSpace(rest)
				switch kind {
				case "img":
					if err := core.SendImage(arg); err != nil {
						fmt.Printf("SEND-ERROR %v\n", err)
					} else {
						fmt.Printf("SENT-IMAGE %q\n", arg)
					}
					continue
				case "file":
					if err := core.SendFile(arg); err != nil {
						fmt.Printf("SEND-ERROR %v\n", err)
					} else {
						fmt.Printf("SENT-FILE %q\n", arg)
					}
					continue
				case "del":
					id, ok := parseRecordID(arg)
					if !ok {
						fmt.Printf("SEND-ERROR 记录编号 %q 无法识别\n", arg)
						continue
					}
					if err := core.DeleteRecord(id); err != nil {
						fmt.Printf("SEND-ERROR %v\n", err)
					} else {
						fmt.Printf("DELETED %s\n", id)
					}
					continue
				}
			}
			if err := core.SendText(line, nil); err != nil {
				fmt.Printf("SEND-ERROR %v\n", err)
			} else {
				fmt.Printf("SENT %q\n", line)
			}
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	select {
	case <-sig:
	case <-time.After(*timeout):
	}
	fmt.Println("STOPPED")
}

// parseRecordID reads a record id written as "origin:seq".
func parseRecordID(s string) (record.ID, bool) {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] != ':' {
			continue
		}
		seq, err := strconv.ParseUint(s[i+1:], 10, 64)
		if err != nil {
			return record.ID{}, false
		}
		return record.ID{Origin: s[:i], Seq: seq}, true
	}
	return record.ID{}, false
}
