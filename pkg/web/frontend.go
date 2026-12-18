package web

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"fmt"
	"path"

	"github.com/gofiber/fiber/v2"
)

//go:embed templates/*.html static/*
var frontend embed.FS

func serveFrontend(app *fiber.App) {
	var fragments bytes.Buffer
	for _, name := range []string{"icons", "dashboard", "dns", "blocklist", "security", "users"} {
		fragments.Write(readAsset("templates/" + name + ".html"))
	}
	fragments.WriteString("</body>")
	shell := asset("html", bytes.Replace(readAsset("templates/index.html"), []byte("</body>"), fragments.Bytes(), 1))
	for _, route := range []string{"/", "/dns", "/blocklist", "/security", "/users"} {
		app.Get(route, shell)
	}
	files, err := frontend.ReadDir("static")
	if err != nil {
		panic(err)
	}
	for _, file := range files {
		name := file.Name()
		app.Get("/"+name, asset(path.Ext(name)[1:], readAsset("static/"+name)))
	}
}

func readAsset(name string) []byte {
	data, err := frontend.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return data
}

func asset(ext string, data []byte) fiber.Handler {
	var buf bytes.Buffer
	writer := gzip.NewWriter(&buf)
	writer.Write(data)
	writer.Close()
	compressed := buf.Bytes()
	tag := fmt.Sprintf(`W/"%x"`, sha256.Sum256(data))
	return func(c *fiber.Ctx) error {
		c.Set("Cache-Control", "no-cache")
		c.Set("Vary", "Accept-Encoding")
		c.Set("ETag", tag)
		if c.Get("If-None-Match") == tag {
			return c.SendStatus(fiber.StatusNotModified)
		}
		c.Type(ext, "utf-8")
		if c.Get("Accept-Encoding") != "" && c.AcceptsEncodings("gzip", "identity") == "gzip" {
			c.Set("Content-Encoding", "gzip")
			return c.Send(compressed)
		}
		return c.Send(data)
	}
}
