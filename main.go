package main

import (
	"embed"
	"io/fs"
	"log"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
)

//go:embed frontend
var assets embed.FS

func main() {
	app := &App{engine: newEngine()}
	ui, err := fs.Sub(assets, "frontend")
	if err != nil {
		log.Fatal(err)
	}
	err = wails.Run(&options.App{
		Title:            "Mixthree",
		Width:            1440,
		Height:           900,
		MinWidth:         1080,
		MinHeight:        700,
		BackgroundColour: options.NewRGB(214, 217, 217),
		AssetServer:      &assetserver.Options{Assets: ui, Handler: app},
		DragAndDrop:      &options.DragAndDrop{EnableFileDrop: true},
		Mac:              &mac.Options{TitleBar: mac.TitleBarHiddenInset(), Appearance: mac.NSAppearanceNameAqua},
		OnStartup:        app.startup,
		OnShutdown:       app.shutdown,
		Bind:             []any{app},
	})
	if err != nil {
		log.Fatal(err)
	}
}
