.PHONY: all web cli frontend clean

all: web

web: frontend
	CGO_ENABLED=0 go build -trimpath -ldflags="-w -s" -tags web -o build/luna-dns ./cmd/luna-dns

cli:
	CGO_ENABLED=0 go build -trimpath -ldflags="-w -s" -o build/luna-dns-cli ./cmd/luna-dns

frontend:
	cd web && npm ci && npm run build

clean:
	rm -rf build pkg/web/static
