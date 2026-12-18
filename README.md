<p align="center">
  <a href="https://github.com/wiredlush/luna-dns">
     <picture>
    <img width="150" src="pkg/web/static/logo.svg"/>
    </picture>
  </a>
  <br />
  <b>luna-dns</b>
  <br /> <br />
 <img src="https://img.shields.io/github/v/release/wiredlush/luna-dns" alt="Release" />
  <a href="https://github.com/wiredlush/luna-dns/actions/workflows/build.yml"><img src="https://github.com/wiredlush/luna-dns/actions/workflows/build.yml/badge.svg" alt="Build"></a>
  <a href="https://github.com/wiredlush/luna-dns/actions/workflows/test.yml"><img src="https://github.com/wiredlush/luna-dns/actions/workflows/test.yml/badge.svg" alt="Test"></a>
</p>
<h4 align="center">DNS forwarder with caching, custom records and blocklists</h4>

---

## Run Luna DNS

Download `luna-dns` for your platform, or build it with Go\:

```bash
make
./build/luna-dns
```

Open https://localhost:8080 and sign in as `admin` with the password printed
on first launch. The dashboard uses a self-signed certificate by default.
Configure the resolver under **DNS Server** and click **Start**. It starts
automatically on subsequent launches until you stop it from the dashboard.

Luna DNS opens or creates `luna-dns.db` next to the executable.
Use `-db /path/to/luna-dns.db` to open an existing database elsewhere.

## Docker

```bash
docker run -d --name=luna-dns \
  -p 127.0.0.1:8080:8080 \
  -p 5355:53/udp \
  -v luna-dns-data:/var/lib/luna-dns \
  --restart unless-stopped \
  wiredlush/luna-dns:latest
```

Use `docker logs luna-dns` for the initial password. This maps DNS to UDP port
5355 on the host and persists SQLite in the `luna-dns-data` volume.

## Resolver

Exact records take precedence over wildcards. Blocklist uploads accept plain
domains, hosts files and AdBlock Plus domain rules. The cache respects upstream
TTLs, refreshes popular records before expiry and caches negative replies with
a valid SOA. The dashboard shows traffic, latency and upstream performance.
