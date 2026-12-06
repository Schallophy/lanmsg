// Command lanmsg is a LAN messaging tool.
//
// It finds other lanmsg nodes on the local network over mDNS and lets you
// send them text, images and files.
package main

import (
	"context"
	"embed"
	"log"
	"os"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"lanmsg/internal/app"
	"lanmsg/internal/store"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	log.SetFlags(0)

	st, err := store.Open()
	if err != nil {
		log.Fatalf("lanmsg: 打开数据目录失败: %v", err)
	}
	defer st.Close()

	core, err := app.New(app.Options{Store: st})
	if err != nil {
		log.Fatalf("lanmsg: 初始化失败: %v", err)
	}
	defer core.Close()

	svc := NewService()
	svc.SetApp(core)

	// The webview fetches received attachments over the asset server.
	attachments := newAttachmentServer()
	svc.SetAttachmentSink(attachments.Register)

	wailsApp := application.New(application.Options{
		Name:        "lanmsg",
		Description: "局域网消息工具",
		Services: []application.Service{
			application.NewService(svc),
		},
		Assets: application.AssetOptions{
			Handler:    application.AssetFileServerFS(assets),
			Middleware: attachments.Middleware,
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
		OnShutdown: func() {
			core.Close()
		},
	})
	// The frontend listens for these events to know that state changed.
	svc.SetEventSink(func(name string, data any) {
		// Make any attachment in an incoming message fetchable.
		if ev, ok := data.(app.Event); ok && ev.Message != nil {
			for _, f := range ev.Message.Files {
				attachments.Register(f.ID, f.Path, f.MIME)
			}
		}
		wailsApp.Event.Emit(name, data)
	})
	// Approval requests are answered by the frontend, which calls back into
	// the service.
	core.SetApprovalHandler(func(view app.PeerView) app.ApprovalDecision {
		wailsApp.Event.Emit("lanmsg:approval", view)
		return app.ApprovalAsk
	})

	win := wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:     "lanmsg",
		Width:     1080,
		Height:    720,
		MinWidth:  880,
		MinHeight: 560,
		// Paint the window in the system appearance, so that switching
		// between light and dark does not flash the wrong colour.
		BackgroundColour: windowBackground(),
	})

	// Start the node once the application is up.
	wailsApp.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(event *application.ApplicationEvent) {
		go func() {
			if err := core.Start(context.Background()); err != nil {
				log.Printf("lanmsg: 启动失败: %v", err)
				wailsApp.Event.Emit("lanmsg:event", app.Event{Type: app.EventNotice, Text: err.Error()})
				return
			}
			go svc.PumpEvents(context.Background())
		}()
	})

	// Keep the native window background in step with the theme. The webview
	// paints over it, but it shows before the first frame and while the
	// theme changes.
	wailsApp.Event.OnApplicationEvent(events.Common.ThemeChanged, func(event *application.ApplicationEvent) {
		if svc.Theme() == "" || svc.Theme() == "system" {
			win.SetBackgroundColour(windowBackground())
		}
	})

	if err := wailsApp.Run(); err != nil {
		log.Printf("lanmsg: 退出: %v", err)
		os.Exit(1)
	}
}
