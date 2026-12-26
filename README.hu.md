[English](README.md) | **Magyar**

# WebRadio Station Manager

Platformfüggetlen, böngészőből használható állomáslista-, metaadat- és logókezelő webalkalmazás beágyazott Go segédszerverrel, ESP32-S3 webrádiókhoz (elsődlegesen [FusionBeat](https://github.com/SimZs/FusionBeat/tree/main "FusionBeat GitHub repó")).

Repó: <https://github.com/ethsol/webradio-station-manager>

![WebRadio Station Manager — Kezelőfelület](docs/images/main-hu.png)

## Áttekintés

A **WebRadio Station Manager** egy független, nulláról írt, saját fejlesztésű Go + React alkalmazás, amellyel bármilyen asztali operációs rendszeren (Windows, Linux, macOS) vagy Docker konténerben kényelmesen kezelhetők a webrádiós állomáslisták, metaadat-források és állomáslogók — a böngésző CORS, Mixed Content, Private Network Access és nem szabványos `ICY 200 OK` korlátozásai nélkül.

> Ez a projekt **nem** tartalmazza az eredeti Windowsos Station Manager program vagy a FusionBeat firmware forráskódját. Nem hivatalos FusionBeat komponens, hanem független, kompatibilis eszköz.

## Fő funkciók

- **FusionBeat V3 szerkesztő tanult gain passthrough támogatással**: Állomásnév, URL, kedvenc jelző (`0`/`1`, max. 96 egyedi URL), EQ műfaj és `MetaSource` (MyOnlineRadio ID vagy státusz URL) szerkesztése. Az opcionális 6. oszlop (`LearnedGainTenthsDB`, `-15.0` .. `+6.0` dB) beolvasáskor, szerkesztéskor és exportáláskor változatlanul megmarad.
- **Fájlműveletek és validáció**: Megnyitás, összefűzés (`skip` / `fill` / `replace` duplikáció-stratégiák), mentés/export (`#FUSIONBEAT_PLAYLIST_V3`), sorrend módosítás, tömeges kijelölés és Undo/Redo. Azonnali kliens- és szerveroldali ellenőrzés a firmware korlátokra (512 állomás, 96 kedvenc, 256 KiB payload).
- **Nyers ICY 200 OK / Ogg / Icecast META Manager**: Háttérben futó worker pool, amely közvetlen TCP/HTTP kapcsolattal elemzi a streameket (`ICY 200 OK`, Ogg Vorbis/FLAC tagek, Icecast `status-json.xsl` / HTML, Shoutcast státusz, Radio Browser fallback) egyszeri, 3 perces vagy 5 perces újraméréssel és valós idejű SSE állapotjelzéssel.
- **Radio Browser és MyOnlineRadio kereső**: Beépített állomáskereső a Radio Browser API-hoz és önálló MyOnlineRadio numerikus ID kereső.
- **Logókereső és 256 KiB palettás PNG konverter**: Jelöltkeresés Radio Browser, MyOnlineRadio, Wikimedia Commons és weboldal ikonok/faviconok alapján, majd átméretezés és kvantálás firmware-barát PNG formátumra (alapértelmezetten `136×136`, `palette256`, max. 256 KiB, `map.csv` kezelés, kötegelt keresés SSE-vel).
- **Élő ESP32-S3 rádiószinkronizálás**: Közvetlen HTTP kliens (`fusionbeat`, legacy alias: `esp32`) szekvenciális, mutex mögötti kérésekkel, `503`/hálózati retry-jal, 5 perces `begin`/`end` karbantartási lease-zel és garantált lezárással, `map.csv` + LittleFS `#storage` 64 KiB biztonsági tartalék ellenőrzéssel, SHA-256 delta szinkronnal és szigorú feltöltési sorrenddel (`map.csv` mindig a playlist újratöltése előtt).
- **Helyi tesztfájl mód**: Offline szerkesztési munkaterület (`local`, legacy alias: `mock`) a rádió flash memóriájának kíméléséhez.
- **Kétnyelvű HU / EN felület angol hibaüzenetekkel**: Fejlécbeli nyelvválasztó (`settings.json` / `localStorage` perzisztencia). Minden backend, API, hálózati és validációs hibaüzenet és napló **mindig angolul** jelenik meg (magyar felületen is látható az eredeti angol hibaüzenet).
- **Előkészített stub**: A `yobbradio` kliens váz az `ENABLE_YOBBRADIO=false` feature flag mögött található, alapértelmezetten rejtve.

Részletes protokoll-, V3 TSV-, `map.csv`- és képszabályok: [docs/architecture-and-protocol.md](docs/architecture-and-protocol.md).

## Képernyőképek

### META Manager (Két-menetes ICY / Ogg / Icecast Analizátor)
![WebRadio Station Manager — META Manager](docs/images/meta-hu.png)

## Telepítés és indítás

### 1. Kész release binárisok (ajánlott)

Töltsd le a platformodnak megfelelő binárist a [GitHub Releases](https://github.com/ethsol/webradio-station-manager/releases) oldalról:

- **Windows (64-bit)**: `webradio-station-manager-windows-amd64.exe`
- **Linux (x86_64)**: `webradio-station-manager-linux-amd64`
- **Linux (ARM64)**: `webradio-station-manager-linux-arm64`
- **macOS (Intel)**: `webradio-station-manager-darwin-amd64`
- **macOS (Apple Silicon)**: `webradio-station-manager-darwin-arm64`

A letöltött fájlok sértetlensége ellenőrizhető a release-hez csatolt `SHA256SUMS.txt` fájllal.

**Használat Windowson:**
1. Másold a `webradio-station-manager-windows-amd64.exe` fájlt egy tetszőleges mappába.
2. Indítsd el dupla kattintással — alapértelmezetten a `127.0.0.1:8080` helyi címre köt (nem ugrik fel tűzfal-ablak), és automatikusan megnyitja a böngészőt. Foglalt `8080`-as port esetén automatikusan szabad portot választ a `8081..8099` tartományból.
3. A fejlécben válts **FusionBeat rádió** módra, add meg a rádió IP-címét vagy hosztnevét (pl. `192.168.1.50` vagy `fusionbeat.local`), majd kattints a **Kapcsolat tesztelése** és a **Beolvasás rádióból** gombra.
4. Szerkeszd kényelmesen helyben a listát és a logókat, majd az **Írás rádióra** gombbal töltsd fel a változtatásokat.
5. Kilépéshez nyomj `Ctrl+C`-t vagy zárd be a konzolablakot.

**Használat Linuxon / macOS-en:**
```bash
chmod +x webradio-station-manager-linux-amd64
./webradio-station-manager-linux-amd64
```

### 2. Docker (`docker compose`)

A konténer alapértelmezetten `LISTEN_ADDR=:8080`, `NO_BROWSER=1` és `ENABLE_YOBBRADIO=false` beállításokkal fut:

```bash
git clone https://github.com/ethsol/webradio-station-manager.git
cd webradio-station-manager
docker compose up --build
```

Nyisd meg a böngészőben: `http://127.0.0.1:8080`.
*(Linuxon `.local` mDNS névfeloldáshoz kommentezd ki a `ports:` blokkot és engedélyezd a `network_mode: host` sort a `docker-compose.yml`-ben.)*

### 3. Build forrásból

A repó alapértelmezett ága a **`master`**. Szükséges eszközök: **Go 1.22+** és **Node.js 20+**.

```bash
git clone https://github.com/ethsol/webradio-station-manager.git
cd webradio-station-manager

# 1. Frontend build (szükséges a go:embed miatt)
cd web && npm ci && npm run build && cd ..

# 2. Ellenőrzés, tesztek és indítás
go vet ./...
go test -race -v ./...
go run ./cmd/server
```

### Cross-compile önálló binárisokra

Fordítás `CGO_ENABLED=0` beállítással és a verzió beágyazásával (`-ldflags`):

```bash
# 1. Először a beágyazott frontend lefordítása
cd web && npm ci && npm run build && cd ..

# 2. Windows (64-bit)
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -trimpath -ldflags="-s -w -X main.version=1.0.0" \
  -o webradio-station-manager-windows-amd64.exe ./cmd/server

# 3. Linux (amd64 / arm64)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -trimpath -ldflags="-s -w -X main.version=1.0.0" \
  -o webradio-station-manager-linux-amd64 ./cmd/server
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
  go build -trimpath -ldflags="-s -w -X main.version=1.0.0" \
  -o webradio-station-manager-linux-arm64 ./cmd/server

# 4. macOS (amd64 / arm64)
CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 \
  go build -trimpath -ldflags="-s -w -X main.version=1.0.0" \
  -o webradio-station-manager-darwin-amd64 ./cmd/server
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 \
  go build -trimpath -ldflags="-s -w -X main.version=1.0.0" \
  -o webradio-station-manager-darwin-arm64 ./cmd/server
```

## Parancssori kapcsolók és környezeti változók

| Kapcsoló | Környezeti változó | Alapértelmezett | Leírás |
|---|---|---|---|
| `--lan` | — | `false` | Kötés minden hálózati interfészre (`:8080`) LAN/Docker eléréshez |
| `--listen` | `LISTEN_ADDR` | `127.0.0.1:8080` | Explicit kötési cím (ha üres, `8080..8099` közt keres szabad portot) |
| `--no-browser` | `NO_BROWSER` | `false` | Ne nyissa meg automatikusan a böngészőt indításkor |
| `--data-dir` | `MOCK_RADIO_DIR` | `./data/mock-radio` | Helyi munkaterület / staging adatmappa |
| — | `MOCK_SEED` | `true` | Mintaállomások létrehozása üres munkaterületen |
| — | `ENABLE_YOBBRADIO` | `false` | Előkészített YobbRádió stub mód engedélyezése a UI-ban |

## Szerző

- **Szabó László „Macsek”** ([@ethsol](https://github.com/ethsol))
- Projekt repó: <https://github.com/ethsol/webradio-station-manager>

## Köszönetnyilvánítás / Credits

Ez a projekt egy független, nulláról írt, saját fejlesztésű Go + React implementáció, és **nem** hivatalos FusionBeat komponens. Köszönet illeti az alábbi alkotókat:

- **Scott Barber** — az eredeti Station Manager koncepciójának és munkafolyamatának megalkotója (*„Station Manager was originally conceived and developed by Scott Barber”*, hivatkozva a `tools/stationmanager_readme.md` dokumentumban).
- **Simon Zsolt (SimZs)** — a [FusionBeat](https://github.com/SimZs/FusionBeat) projekt, az ESP32-S3 firmware és a rádió oldali protokoll (V3 playlist, `map.csv`, HTTP végpontok és logószabályok) készítője.

## Felelősségkizárás és külső szolgáltatások

- **Külső szolgáltatások**: A stream-elemzés, állomáskeresés, metaadat-lekérdezés és logókeresés külső szolgáltatásokon keresztül történik (többek között **Radio Browser API**, **Wikimedia Commons**, **MyOnlineRadio**, valamint az egyes rádióadók szerverei). Ezek elérhetősége és válasza a külső szolgáltatóktól függ.
- **Szerzői jogok és védjegyek**: Minden állomáslogó, név, audiostream és metaadat az adott rádióadót / jogtulajdonost illeti.
- **Garancia**: A szoftver **„AS IS”** (ahogy van), mindenféle garanciavállalás nélkül használható (lásd [LICENSE](LICENSE)). A rádióra írás előtt ajánlott biztonsági mentést készíteni a **Mentés (Export)** gombbal.

## Licenc

[MIT License](LICENSE) alatt publikálva.
Copyright (c) 2026 László Szabó (ethsol).
