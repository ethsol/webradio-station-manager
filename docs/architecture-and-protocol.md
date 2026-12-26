# WebRadio Station Manager – Architektúra és Protokoll Specifikáció

## 1. Projekt célja és kontextusa

A **WebRadio Station Manager** (`webradio-station-manager`) egy platformfüggetlen, böngészőből használható állomáslista- és logókezelő webalkalmazás és Go alapú helyi segédszerver.

Elsődleges célplatformja a **FusionBeat** ESP32-S3 alapú webrádió projekt:
- GitHub: https://github.com/SimZs/FusionBeat
- Referencia specifikáció: `tools/stationmanager_readme.md` a FusionBeat repóban

Az alkalmazás kiváltja a Windows-exkluzív `FusionBeatStationManager.exe` és `MyOnlineRadioIdLookup.exe` eszközöket, és kiküszöböli a böngésző sandbox korlátait (CORS, Mixed Content, Private Network Access, illetve a nem szabványos `ICY 200 OK` streamek elutasítása). Emellett a `RadioClient` interfész mögött előkészített egy 3. rádiómód (**YobbRádió**) is, amely alapértelmezetten feature flag (`ENABLE_YOBBRADIO=false`) mögött rejtve van.

Ez a dokumentum önmagában, külső fájlok nélkül is tartalmazza az implementált protokoll-, formátum- és logószabályokat.

---

## 2. Technológiai stack és architektúra

### Backend (`cmd/server/`, `internal/`)
- **Nyelv:** Go 1.22+ (tisztán stdlib, CGO nélkül fordítható)
- **Feladatköre:**
  1. A lefordított frontend statikus fájljainak beágyazott kiszolgálása (`go:embed`, `web/embed.go`).
  2. REST API + valós idejű SSE (Server-Sent Events) állapotközvetítés a szinkronizálási, META-elemzési és logókeresési háttérfeladatokhoz.
  3. Rádió-kommunikáció proxylása és absztrakciója a `radio.RadioClient` interfész mögött.
  4. Nyers TCP/HTTP stream-olvasás (`ICY 200 OK`, Ogg Vorbis/FLAC, Icecast/Shoutcast státuszoldalak).
  5. Képek letöltése, dekódolása (PNG, JPEG, GIF, ICO; WebP a böngészőben konvertálva PNG-re), átméretezése és kvantálása.
- **Hibaüzenetek és naplózás:** Minden backend hibaüzenet, validációs hibaüzenet, API-válasz hiba és naplóbejegyzés **angol nyelvű**, függetlenül a UI nyelvválasztásától (HU / EN).
- **Csomagolás és terjesztés:**
  - Multi-stage `Dockerfile` + `docker-compose.yml` (`LISTEN_ADDR=:8080`, `NO_BROWSER=1`, `ENABLE_YOBBRADIO=false`).
  - Cross-compile támogatás Linux / macOS / Windows célokra (`CGO_ENABLED=0`).
  - Asztali mód: alapértelmezetten `127.0.0.1:8080` (foglalt portnál `8081..8099`), automatikus böngésző-megnyitással.

### Frontend (`web/`)
- **Stack:** Vite + React 19 + TypeScript.
- **Nyelvi támogatás:** Teljes kétnyelvű (**HU / EN**) i18n réteg, fejlécbeli nyelvválasztóval (`settings.json` / `localStorage` perzisztenciával). A hibaüzenetek magyar felületen is megjelenítik az eredeti angol backend/validációs hibaüzenetet.
- **Kommunikáció:** Kizárólag a Go backend REST/SSE API-jával kommunikál.

---

## 3. Rádiómódok (`RadioClient` réteg)

A `settings.json` / `PUT /api/settings` és a `RadioClient` réteg három módot kezel:

| Kanonikus mód | Legacy alias | UI címke (HU / EN) | Implementáció | Státusz |
|---|---|---|---|---|
| `local` | `mock` | Helyi tesztfájl / Local test file | `MockRadioClient` (`internal/radio/mock.go`) | Aktív, alapértelmezett |
| `fusionbeat` | `esp32` | FusionBeat rádió / FusionBeat radio | `Esp32RadioClient` (`internal/radio/esp32.go`) | Aktív |
| `yobbradio` | – | YobbRádió / YobbRadio | `YobbRadioClient` (`internal/radio/yobbradio.go`) | Stub (`ENABLE_YOBBRADIO=false`) |

**Visszafelé kompatibilitás:**
- Ha egy korábbi `settings.json` vagy `localStorage` `"mock"` értéket tárol, automatikusan `"local"` módra normalizálódik.
- Ha `"esp32"` értéket tárol, automatikusan `"fusionbeat"` módra normalizálódik.
- Ha `"yobbradio"` szerepel kikapcsolt feature flag mellett, a beállítások betöltésekor biztonságosan `"local"` módra esik vissza; explicit `PUT /api/settings` kérésnél HTTP `400` angol hibaüzenet érkezik.
- Az `ENABLE_YOBBRADIO=true` környezeti változó nélkül a YobbRádió mód sem a fejlécben, sem a választható módok között nem jelenik meg.

---

## 4. FusionBeat ESP32-S3 HTTP protokoll

Az `Esp32RadioClient` közvetlenül a fizikai FusionBeat firmware HTTP végpontjaival kommunikál.

### Kapcsolati és szálbiztonsági szabályok
- **Szekvenciális kérések:** Minden HTTP hívás egyetlen mutex (`reqMu`) mögött fut, tiszteletben tartva az ESP32 httpd max. 2 egyidejű kliens-socket korlátját.
- **Connection reuse kikapcsolva:** `DisableKeepAlives: true`, `req.Close = true`, `Proxy: nil` (helyi LAN forgalom sosem megy proxyra).
- **Timeoutok:** Általános kérés `12 s`, feltöltés `25 s`, TCP dial `5 s`.
- **Újrapróbálkozás:** Legfeljebb 3 kísérlet `HTTP 503` (busy) vagy átmeneti hálózati hiba (timeout, EOF, connection reset, broken pipe) esetén, növekvő késleltetéssel (`300 ms * attempt`).
- **Hoszt normalizálás:** Elfogad IP-címet (`192.168.1.50`), mDNS nevet (`fusionbeat.local`) vagy teljes `http://` / `https://` URL-t; más séma elutasításra kerül.

### Végpontok

#### 1. `GET /api/player`
Lekérdezi a lejátszó állapotát (`application/json`). Használt mezők:
- `ready`, `playing`, `paused`, `standby` (`bool`)
- `station`, `count`, `volume` (`int`), `muted` (`bool`)
- `station_manager` (`bool`) – aktív karbantartási mód
- `playlistRevision`, `logoRevision` (`uint32`)
- `stationName`, `artist`, `title`, `codec`, `wifiSsid`, `wifiIp` (`string`)

#### 2. `POST /api/station-manager`
Karbantartási munkamenet (`begin` / `end`) kezelése, ami biztonságosan szünetelteti / visszaállítja a lejátszást a lista- és logófeltöltés alatt.
- Kötelező fejléc: `X-FusionBeat-Manager: 1`
- `Content-Type: text/plain`
- Törzs: `begin` (5 perces lease) vagy `end`
- Elfogadott válasz: `200 OK` vagy `202 Accepted`
- Kliens garancia:
  - A `begin` lease automatikusan megújul `2 perc 30 másodpercenként`.
  - Hiba vagy kontextus-megszakítás esetén is (`context.WithoutCancel`) garantáltan kimegy az `end`.

#### 3. `GET /api/playlist`
Visszaadja az aktuális playlistet (`text/plain; charset=utf-8`) FusionBeat V3 (vagy kompatibilis V2) TSV formátumban.

#### 4. `POST /api/playlist`
Feltölti a validált V3 playlistet (és opcionális 6. gain oszlopot), majd élő újratöltést indít a rádión.
- Kötelező fejléc: `X-FusionBeat-Editor: 1`
- `Content-Type: text/plain; charset=utf-8`
- Törzs: validált V3 TSV (`<= 256 KiB`)
- Elfogadott válasz: `200 OK` vagy `202 Accepted`

#### 5. `GET /api/station-logo?list=1`
Tabulátorral elválasztott lista a tárolt logófájlokról és a LittleFS tárhely-állapotról:
```tsv
#storage	1048576	204800
bartok_radio.png	12456
map.csv	512
```
- A `#storage\t<totalBytes>\t<usedBytes>` sorból számolódik a szabad hely (`free = max(0, total - used)`).
- A kötelező biztonsági tartalék: **64 KiB (`65536` bájt)**.

#### 6. `GET /api/station-logo?name=<filename>`
Letölt egy konkrét logót (`image/png`) vagy a `map.csv` (`text/csv; charset=utf-8`) fájlt.

#### 7. `POST /api/station-logo`
Feltölt egy PNG logót vagy a `map.csv` fájlt.
- Kötelező fejlécek:
  - `X-FusionBeat-Logo: 1`
  - `X-FusionBeat-Filename: <filename>`
- `Content-Type`: `image/png` (PNG esetén) vagy `text/csv; charset=utf-8` (`map.csv` esetén)
- Törzs: nyers fájl (`<= 256 KiB`; PNG esetén érvényes `\x89PNG\r\n\x1a\n` fejléc kötelező)
- Elfogadott válasz: `200 OK` vagy `201 Created`

#### 8. `DELETE /api/station-logo?name=<filename>`
Töröl egy árva `.png` logót.
- Kötelező fejléc: `X-FusionBeat-Logo: 1`
- Elfogadott válasz: `200 OK` vagy `204 No Content`
- **Védett fájlok (törlésük tilos):** `map.csv` és `plmode*.png` (`plmodeweb.png`, `plmodesd.png`, `plmodedlna.png`, `plmodebt.png`).

#### Hibakódok leképezése
- `400 Bad Request` → `ErrBadRequest`
- `403 Forbidden` → `ErrForbidden` (hiányzó fejléc vagy védett fájl)
- `404 Not Found` → `ErrNotFound`
- `413 Payload Too Large` → `ErrPayloadTooLarge` (> 256 KiB)
- `503 Service Unavailable` → `ErrServiceUnavailable` (automatikus retry)
- `507 Insufficient Storage` → `ErrInsufficientStorage` (LittleFS helyhiány a 64 KiB tartalékkal együtt)

### Szigorú szinkronizálási sorrend (`PushFromStaging`)
1. **Előzetes validáció (még session előtt!):** lista-, kedvenc-, gain-, méret-, fájlnév- és PNG-magic ellenőrzés; `map.csv`-ben hivatkozott helyi fájlok meglétének ellenőrzése; LittleFS szabad tárhely becslése a **64 KiB** tartalékkal és az árva törlésekkel számolva.
2. `POST /api/station-manager` → `begin` (lease refresh indítással)
3. `DELETE /api/station-logo?name=...` – csak a nem hivatkozott, nem védett árva `.png` fájlok törlése
4. `POST /api/station-logo` – új vagy módosított `.png` logók feltöltése (változatlan fájlokat méret + SHA-256 `.sync-manifest.json` alapján kihagyja)
5. `POST /api/station-logo` – **`map.csv` mindig legutoljára** (ez indítja a firmware `ReloadStationLogos` műveletét)
6. `POST /api/playlist` – V3 lista (+ opcionális 6. gain oszlop)
7. `POST /api/station-manager` → `end` (hiba esetén is garantált)

### Beolvasási sorrend (`PullToStaging`)
1. `begin` → `GET /api/player` → `GET /api/playlist` → `GET /api/station-logo?list=1`
2. `map.csv` letöltése (ha létezik), majd csak a hiányzó/módosult `.png` fájlok letöltése (`.sync-manifest.json` SHA-256 alapján)
3. Sikeres letöltés után atomi mentés a helyi munkaterületre (staging), elavult helyi logók takarítása
4. Garantált `end`

---

## 5. FusionBeat V3 playlist formátum (+ opcionális 6. gain oszlop)

UTF-8 kódolású, tabulátorral elválasztott (TSV) szövegfájl, LF sorvégekkel (beolvasáskor CRLF, CR és UTF-8 BOM is támogatott).

### Fejléc
```tsv
#FUSIONBEAT_PLAYLIST_V3
```
Beolvasáskor a `#FUSIONBEAT_PLAYLIST_V2` és a `#` komment sorok is kompatibilisek, de a sémafejléc csak az első állomássor előtt szerepelhet. Mentés/export mindig `#FUSIONBEAT_PLAYLIST_V3` fejléccel történik.

### Oszlopok

| # | Mező | Kötelező | Korlát / szabály |
|---|---|---|---|
| 1 | `Name` | Igen | 1..95 UTF-8 bájt (`char[96]`), tab és vezérlőkarakter tiltott |
| 2 | `URL` | Igen | 1..255 ASCII karakter, csak `http://` vagy `https://`, érvényes host és port (1..65535); szóköz (`%20` kell), `#`, `\`, `user:pass@`, nem-ASCII és vezérlőkarakter tiltott |
| 3 | `Favorite` | V3-ban igen | Kizárólag `0` vagy `1` |
| 4 | `Genre` | Nem | Üres vagy max. 15 bájt; engedélyezett EQ kódok (case-insensitive kanonizálva): `Custom`, `Pop`, `Blues`, `Rock`, `Metal`, `Jazz`, `Country`, `Reggae`, `Swing`, `Voice`, `Soul`, `DrumAndBass`, `Techno`, `Disco` |
| 5 | `MetaSource` | Nem | Üres, **1..9 ASCII számjegy** (MyOnlineRadio ID), vagy a 2. oszlop szabályainak megfelelő `http://` / `https://` URL (max. 255 karakter) |
| 6 | `LearnedGainTenthsDB` | Opcionális | Firmware hangerő-normalizálási profil: tized-dB érték (`-15.0` .. `+6.0` dB, belsőleg `-150` .. `60`), `%+.1f` formátumban kiírva, csak ha jelen van (ha nincs érték, a sor pontosan 5 oszlopos marad!) |

### Összesített firmware korlátok
- Max. **512** állomás (`MaxStations`)
- Max. **96** egyedi kedvenc állomás URL szerint (`MaxFavorites`)
- Max. **256** tanult gain profil (`MaxEsp32GainProfiles`)
- Max. **256 KiB** (`262144` bájt) teljes playlist payload (`MaxEsp32PayloadBytes`)
- A rádióra íráshoz legalább 1 állomás kötelező.

### Példa
```tsv
#FUSIONBEAT_PLAYLIST_V3
Bartók Rádió	https://icast.connectmedia.hu/4741/mr3.mp3	1		
Petőfi Rádió	https://icast.connectmedia.hu/4738/mr2.mp3	1	Pop	198	-2.5
SomaFM Groove Salad	https://ice1.somafm.com/groovesalad-128-mp3	0	Jazz	https://ice1.somafm.com/status-json.xsl?mount=/groovesalad-128-mp3
```

---

## 6. `map.csv` és PNG állomáslogó szabályok

### `map.csv` formátum
- UTF-8 TSV fájl, maximálisan **512** bejegyzés.
- Kiírási formátum: `station_name\tfilename.png\n`
- Beolvasáskor támogatja a `station_name\tfilename.png` és a `station_name\turl\tfilename.png` sorokat is (UTF-8 BOM és `#` komment sorok átugrásával).
- Állomásnév kulcs normalizálás (`NormalizeStationKey`): leading/trailing whitespace levágása és egyetlen vezető `.` (kedvenc-jelölő) eltávolítása; max. **95 bájt**, tab és újsor tiltott.
- Keresési sorrend (`LookupFilename`): pontos bájt-egyezés először, utána ASCII case-insensitive egyezés.

### PNG fájlnév-szabályok (`IsValidLogoFilename` / `IsValidEsp32LogoName`)
- A `map.csv` mindig engedélyezett speciális név.
- Egyébként:
  - Hossz: **5..48** karakter (`MaxFilenameLen = 48`).
  - Kisbetűs `.png` kiterjesztés.
  - Engedélyezett karakterek: `[a-zA-Z0-9_.-]`.
  - Tilos a vezető `.` és a `..` részsztring (path traversal védelem).
- Automatikus névgenerálás: ékezet-transzliteráció kisbetűs ASCII slugra (`_`), max. 44 char stem + `.png`; ütközésnél `_2`, `_3`, ... (szükség esetén hash utótag); védett `plmode*.png` nevek esetén `st_` előtag.

### Védett fájlok
- `map.csv`
- `plmodeweb.png`, `plmodesd.png`, `plmodedlna.png`, `plmodebt.png` (és minden `plmode*.png`)

Ezeket a szinkronizáló és logótörlő sosem törli és nem kezeli árva állomáslogóként.

### Képfeldolgozási szabályok (`Logo options`)
- Kimeneti formátum: valódi PNG (`\x89PNG\r\n\x1a\n`).
- Alapértelmezett méret: **136×136 px** (`ArtworkDimension = 136`, állítható 16..256 px között).
- Illesztési módok: `contain`, `cover`, `stretch`.
- Színmódok: `palette16`, `palette64`, `palette128`, `palette256` (alapértelmezett), `rgba32`, `rgb24`.
- Minőség: `1..100` (alapértelmezett `85`).
- Háttérszín: `""` (átlátszó) vagy `#RRGGBB`.
- Fájlméret-korlát a rádión: **max. 256 KiB** (`262144` bájt) logónként.
- Letöltési/feltöltési forráskorlát: max. 4 MiB, max. 4096×4096 px dekódolás, min. 16×16 px. Támogatott forrásformátumok: PNG, JPEG, GIF, ICO (a böngésző a WebP fájlokat feltöltés előtt PNG-re alakítja).

---

## 7. Fő funkcionális modulok

- **Lista- és fájlkezelés:** `Open`, `Merge` (`skip` / `fill` / `replace` duplikáció-stratégiával), `Save`, táblázatos szerkesztés, tömeges kijelölés, sorrend módosítása, `Undo / Redo`.
- **Állomáskeresők:** Radio Browser API keresés és beépített MyOnlineRadio ID kereső.
- **Logókezelés:** kandidátuskeresés (Radio Browser, MyOnlineRadio, Wikimedia, HTML meta/favicon), kézi feltöltés/URL, előnézet és kötegelt `Find missing` / `Find selected` háttérfeladat SSE-vel.
- **META Manager:** párhuzamosított worker pool, `ICY 200 OK` / Ogg Vorbis-FLAC / Icecast / Shoutcast státuszoldal / Radio Browser fallback elemzés, egyszeri / 3 perces / 5 perces újramérés, SSE progress.

---

## 8. Köszönetnyilvánítás / Credits és függetlenség

A **WebRadio Station Manager** egy független, nulláról írt, saját fejlesztésű Go + React alkalmazás (szerző: **Szabó László „Macsek” / László "Macsek" Szabó**, [@ethsol](https://github.com/ethsol), repó: https://github.com/ethsol/webradio-station-manager). Nem tartalmazza az eredeti Windowsos Station Manager program vagy a FusionBeat firmware forráskódját, és **nem hivatalos FusionBeat komponens**, hanem független kompatibilis eszköz.

- **Scott Barber** – az eredeti Station Manager koncepciójának és munkafolyamatának megalkotója (*"Station Manager was originally conceived and developed by Scott Barber"*, `tools/stationmanager_readme.md`).
- **Simon Zsolt (SimZs)** – a [FusionBeat](https://github.com/SimZs/FusionBeat) projekt, az ESP32-S3 firmware és a rádió oldali protokoll (V3 playlist, `map.csv`, HTTP végpontok) készítője.

Licenc: [MIT License](../LICENSE) — Copyright (c) 2026 László Szabó (ethsol).

---

## 9. Fejlesztési és ellenőrzési parancsok

```bash
# Frontend build (go:embed előtt kötelező)
cd web && npm ci && npm run build && cd ..

# Go ellenőrzés, tesztek és szerver indítás
go vet ./...
go test -race -v ./...
go run ./cmd/server

# Önálló Windows .exe cross-compile (verzióval)
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -trimpath -ldflags="-s -w -X main.version=1.0.0" \
  -o webradio-station-manager-windows-amd64.exe ./cmd/server
```
