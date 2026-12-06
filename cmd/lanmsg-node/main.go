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
	"strings"
	"syscall"
	"time"

	"lanmsg/internal/app"
	"lanmsg/internal/store"
)

func main() {
	dataDir := flag.String("data", "", "data directory")
	invite := flag.String("invite", "", "invite code to adopt")
	generate := flag.Bool("generate-invite", false, "generate a new invite code and print it")
	name := flag.String("name", "", "display name")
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

	core, err := app.New(app.Options{Store: st})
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

	// Accept every peer: this harness has no user to ask.
	core.SetApprovalHandler(func(view app.PeerView) app.ApprovalDecision {
		fmt.Printf("APPROVE %s %s\n", view.ID, view.Name)
		return app.ApprovalAllow
	})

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
			// "img <path>" sends an image, "file <path>" a file, anything
			// else is a text message.
			if kind, rest, ok := strings.Cut(line, " "); ok {
				path := strings.TrimSpace(rest)
				switch kind {
				case "img":
					if err := core.SendImage(path); err != nil {
						fmt.Printf("SEND-ERROR %v\n", err)
					} else {
						fmt.Printf("SENT-IMAGE %q\n", path)
					}
					continue
				case "file":
					if err := core.SendFile(path); err != nil {
						fmt.Printf("SEND-ERROR %v\n", err)
					} else {
						fmt.Printf("SENT-FILE %q\n", path)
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
