.PHONY: all clean

all:
	CGO_ENABLED=0 go build -trimpath -ldflags="-w -s" -o build/luna-dns ./cmd/luna-dns

clean:
	rm -f build/luna-dns build/luna-dns.exe
