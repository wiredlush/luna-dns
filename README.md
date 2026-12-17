<p align="center">
  <a href="https://github.com/wiredlush/luna-dns">
     <picture>
    <img width="150" src="web/public/logo.svg"/>
    </picture>
  </a>
  <br />
  <b>luna-dns</b>
  <br /> <br />
 <img src="https://img.shields.io/github/v/release/wiredlush/luna-dns" alt="Release" />
  <a href="https://github.com/wiredlush/luna-dns/actions/workflows/build.yml" /><img src="https://github.com/wiredlush/luna-dns/actions/workflows/build.yml/badge.svg" alt="Build"></a>
  <a href="https://github.com/wiredlush/luna-dns/actions/workflows/test.yml" /><img src="https://github.com/wiredlush/luna-dns/actions/workflows/test.yml/badge.svg" alt="Test"></a>
</p>
<h4 align="center">Straightforward DNS forwarder with cache, custom hosts and blocklists support</h3>

---

## Deployment

### Web dashboard

Build with Go and Node.js, or download the `luna-dns` archive for your platform.

```bash
make
./build/luna-dns
```

Open https://localhost:8080. The first run prints the generated password for the
`admin` user. Start the DNS resolver and configure auto-start from the dashboard.
Without a custom TLS certificate, the dashboard uses a self-signed certificate.

SQLite stores the web configuration in `luna-dns/luna-dns.db` under your OS user
configuration directory. An existing database next to the executable is still
used for compatibility. Move it out of `build/` before running `make clean`, and
use `-db /path/to/luna-dns.db` to select its new location.

### Headless resolver

Use this variant to keep an existing YAML deployment or run without the
dashboard. It only needs Go to build.

```bash
make cli
./build/luna-dns-cli config.yml
```

### Docker

Use the `web` tag for the dashboard with a persistent database volume.

```bash
docker run -d --name=luna-dns \
  -p 127.0.0.1:8080:8080 \
  -p 5355:53/udp \
  -v luna-dns-data:/var/lib/luna-dns \
  --restart unless-stopped \
  wiredlush/luna-dns:web
```

For YAML deployments, use `wiredlush/luna-dns:cli` and mount your config at
`/etc/luna-dns/config.yml`. The `latest` tag still runs the CLI for compatibility.

## CLI configuration

A sample configuration is provided in the root of this repository (`config.yml`).

```yml
addr: "0.0.0.0:5355" # the address luna-dns will bind to
network: "udp" # luna-dns server protocol (udp or tcp supported)
cache_ttl: 14400 # after how long the cached data is cleared (expressed in seconds)

# if a valid file path is set the logs will be written to that file
# leave empty to disable log file
log_file: "test.log"

# remote dns servers to forward requests to (if not matching custom hosts)
dns:
  - addr: "8.8.8.8:53" # remote dns addr string
    network: "tcp" # remote dns protocol (udp or tcp supported)
  - addr: "8.8.4.4:53"
    network: "udp"

# custom hosts entries
hosts:
  - host: google.com # custom host domain or pattern (wildcards supported)
    ip: 127.0.1.1 # custom host ip
  - host: "test.com"
    ip: 127.0.0.1
  - host: "*.test.com" # wildcard pattern example
    ip: 127.0.0.1

# luna-dns supports blocklists from local files.
# Supported formats: plain domain, AdBlock Plus (||domain^) and hosts file (0.0.0.0 domain).
# Every blocked record resolves to 0.0.0.0
blocklists:
  - /path/to/blocklist.txt
```
