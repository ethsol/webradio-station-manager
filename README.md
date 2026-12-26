# WebRadio Station Manager

Platformfüggetlen, böngészőből használható Station Manager webalkalmazás és Go alapú helyi segédszerver webrádiókhoz.

## FusionBeat projekt referencia
Ez a projekt elsődlegesen a **FusionBeat** ESP32-S3 webrádióhoz készült, teljes kompatibilitással annak V3 playlist formátumához, HTTP protokolljához és logókezelési szabályaihoz:
- GitHub repó: https://github.com/SimZs/FusionBeat
- Eszköz- és protokoll-referencia: `tools/stationmanager_readme.md` a `SimZs/FusionBeat` repóban
- Önálló belső specifikáció: [docs/architecture-and-protocol.md](docs/architecture-and-protocol.md)

## Fő funkciók
- `cmd/server/` – Go HTTP szerver, beágyazott (`go:embed`) SPA kiszolgálással, asztali móddal (`127.0.0.1:8080`, automatikus `8081..8099` portkereséssel) és automatikus böngésző-megnyitással
- `internal/radio/`:
  - **Helyi tesztfájl / Local test file** (`local`, legacy alias: `mock`) – `MockRadioClient` helyi munkaterület (staging) gyors, flash-koptatás nélküli szerkesztéshez
  - **FusionBeat rádió / FusionBeat radio** (`fusionbeat`, legacy alias: `esp32`) – `Esp32RadioClient`, teljes HTTP kliens a FusionBeat ESP32-S3 végpontjaihoz (szekvenciális kérések mutex mögött, `503`/hálózati retry, `begin`/`end` 5 perces lease-zel és garantált lezárással, `map.csv` + LittleFS `#storage` 64 KiB biztonsági tartalék ellenőrzés, szigorú feltöltési sorrend)
  - **YobbRádió** (`yobbradio`) – előkészített stub (`internal/radio/yobbradio.go`) feature flag mögött (`ENABLE_YOBBRADIO=false`, alapértelmezetten nem látható és nem választható a UI-ban)
- `internal/api/` – REST + SSE API végpontok (beállítások perzisztálása, `POST /api/radio/test`, `POST /api/radio/read`, `POST /api/radio/write`, `/api/radio/sync/.../events`, META Manager, Radio Browser, MyOnlineRadio ID kereső, logókereső/konverter)
- **Kétnyelvű felület (HU / EN)** – fejlécbeli nyelvválasztó, perzisztálva a `localStorage`-ban és a böngészőbeállításokban. Minden backend, API, hálózati és validációs hibaüzenet és napló **mindig angolul** jelenik meg (magyar felületen is látható az eredeti angol hibaüzenet).
- `Dockerfile` és `docker-compose.yml` – multi-stage konténerbuild (`NO_BROWSER=1`, `ENABLE_YOBBRADIO=false` alapértelmezve)

## Fejlesztői futtatás (lokálisan)
```bash
# 1. Frontend build (szükséges a go:embed miatt)
cd web && npm install && npm run build && cd ..

# 2. Ellenőrzés, tesztek és szerver indítás
go vet ./...
go test -race -v ./...
go run ./cmd/server
```
Asztali módban a szerver automatikusan a `127.0.0.1:8080` címen indul (foglalt portnál `8081..8099` között keres szabad portot), és megnyitja az alapértelmezett böngészőt.

### Parancssori kapcsolók és környezeti változók
- `--lan` – kötés `:8080`-ra (minden hálózati interfész, Docker/LAN eléréshez)
- `--listen` / `LISTEN_ADDR` – explicit kötési cím (pl. `127.0.0.1:8080` vagy `:8080`)
- `--no-browser` / `NO_BROWSER=1` – ne nyissa meg automatikusan a böngészőt indításkor
- `--data-dir` / `MOCK_RADIO_DIR` – helyi munkaterület / adatmappa (alapértelmezett: `./data/mock-radio`)
- `MOCK_SEED` – mintaállomások létrehozása üres munkaterületen (alapértelmezett: `true`)
- `ENABLE_YOBBRADIO` – YobbRádió előkészített mód engedélyezése (alapértelmezett: `false`)

## Önálló Windows `.exe` készítése (cross-compile)
Linuxról vagy macOS-ről egyetlen önálló, futtatható Windows bináris (a beágyazott webes UI-val együtt):

```bash
# 1. Frontend lefordítása
cd web && npm ci && npm run build && cd ..

# 2. Windows 64-bit .exe fordítása (CGO nélkül)
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -trimpath -ldflags="-s -w" \
  -o webradio-station-manager.exe ./cmd/server
```

### Használat Windowson
1. Másold a `webradio-station-manager.exe` fájlt egy tetszőleges mappába.
2. Indítsd el dupla kattintással — alapértelmezetten a `127.0.0.1:8080` helyi címre köt (nem ugrik fel Windows tűzfal-ablak), és automatikusan megnyitja a böngészőt.
3. Ha a `8080`-as port foglalt, automatikusan választ egy szabad portot `8081..8099` között.
4. A fejlécben válts **FusionBeat rádió** módra, add meg a rádió IP-címét (pl. `192.168.1.50` vagy `fusionbeat.local`), majd kattints a **Kapcsolat tesztelése** és a **Beolvasás rádióból** gombra.
5. Szerkeszd a listát és a logókat kényelmesen helyben (nem koptatja a rádió flash memóriáját), majd az **Írás rádióra** gombbal töltsd fel a változtatásokat.
6. Kilépéshez nyomj `Ctrl+C`-t vagy egyszerűen zárd be a konzolablakot.

## Docker futtatás
A `Dockerfile` alapértelmezetten `LISTEN_ADDR=:8080`, `NO_BROWSER=1` és `ENABLE_YOBBRADIO=false` beállítással fut:
```bash
docker compose up --build
```
*(Linuxon `.local` mDNS névfeloldáshoz kapcsold be a `network_mode: host` opciót a `docker-compose.yml`-ben.)*
