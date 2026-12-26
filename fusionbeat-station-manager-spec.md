# FusionBeat Web Station Manager – Specifikáció és Fejlesztési Prompt

## 1. Projekt célja és kontextusa
Készíts egy platformfüggetlen, böngészőből használható Station Manager webalkalmazást és helyi segédszervert a **FusionBeat** ESP32-S3 alapú webrádió projekthez (`https://github.com/SimZs/FusionBeat`), amely kiváltja a jelenlegi Windows-exkluzív `FusionBeatStationManager.exe` és `MyOnlineRadioIdLookup.exe` eszközöket.

A cél a teljes kompatibilitás a FusionBeat `V3` listafájljával és a `stationmanager_readme.md`-ben leírt funkciókkal, miközben kiküszöböli a böngésző sandbox korlátait (CORS, Mixed Content, Private Network Access, valamint a nem szabványos `ICY 200 OK` streamek elutasítása).

---

## 2. Technológiai stack és architektúra

### Backend (Helyi segédszerver + proxy + stream elemző)
- **Nyelv:** Go (1.22+)
- **Feladatköre:**
  1. A lefordított frontend statikus fájljainak kiszolgálása (`go:embed` segítségével, így egyetlen bináris/konténer az egész).
  2. REST API + valós idejű állapotközvetítés (SSE vagy WebSocket) a háttérben futó hosszú folyamatokhoz.
  3. Rádió-kommunikáció proxylása (`RadioClient` interfész mögött, kezdetben `MockRadioClient`-tel, később a valós ESP32 végpontokkal).
  4. Nyers TCP/HTTP stream-olvasás az `ICY 200 OK`, Ogg Vorbis/FLAC és Icecast státuszoldalak feldolgozásához.
  5. Képek letöltése és átalakítása (átméretezés, minőség/színmélység beállítása).
- **Csomagolás és terjesztés:**
  - `Dockerfile` (multi-stage build, kicsi `alpine`/`distroless` image) + `docker-compose.yml` (megjegyzéssel az IPv4 vs. Linux `network_mode: host` mDNS használathoz).
  - Cross-compile támogatás önálló futtatható binárisokhoz (Linux, macOS, Windows), amely indításkor elindítja a lokális HTTP szervert (pl. `:8080`).

### Frontend (Böngészős UI)
- Modern, letisztult SPA (pl. TypeScript + React / Vue / Svelte + Tailwind vagy tiszta komponenskészlet), amely reszponzív asztali gépen és mobilon/tableten is.
- A frontend kizárólag a Go backend API-jával kommunikál (nincsenek közvetlen külső CORS-problémák).

---

## 3. Fő funkcionális modulok

### A. Lista- és fájlkezelés (`FusionBeat V3`)
- Helyi fájl megnyitása (`Open list`), összefűzés duplikáció-kezeléssel (`Merge`), letöltés/mentés (`Save list`).
- Tabulátorral elválasztott (TSV), 5 oszlopos `FusionBeat V3` formátum pontos kezelése.
- Szigorú validáció: különösen az 5. oszlop (`META ID / URL`) ellenőrzése (max. 255 ASCII karakter, szóközök `%20`-ként, tiltott `#` és hitelesítő adatok elkerülése).
- Táblázatos szerkesztés, tömeges kijelölés, sorrend módosítása, `Undo / Redo` előzménykezelés.

### B. Kommunikáció a rádióval (`RadioClient` interfész)
- `Radio IP` (és opcionálisan port) beállítása és perzisztálása.
- `Read from radio`: aktuális lista (és ha támogatott, logók) beolvasása a munkaterületre.
- `Write to radio`: módosított lista és feldolgozott logók feltöltése.
- **Fontos:** Fejlesztés során `RadioClient` Go interfész mögé zárva készüljön! Kezdetben `MockRadioClient` (helyi mappa/fájl szimuláció) szolgálja ki, amíg a valós ESP32 végpont-specifikáció be nem épül.

### C. Állomáskeresők integrálása
- **Radio Browser search:** keresés név, ország, tag alapján a nyilvános Radio Browser API-n keresztül; egykattintásos hozzáadás a listához.
- **Manual URL:** állomás kézi felvétele és szerkesztése.
- **MyOnlineRadio ID lookup:** a különálló segédprogram funkciójának beépítése közvetlenül a felületre, hogy a `META ID / URL` mező egyből kitölthető legyen vele.

### D. Logókezelés (`Logo options` és `LOGO` műveletek)
- Hiányzó vagy kijelölt állomáslogók keresése (`Find all missing`, `Find selected` – pl. Radio Browser `favicon`, weboldal meta/favicon, vagy kézi képfeltöltés).
- Képfeldolgozó pipeline a Go backendben (`Logo options`: felbontás, minőség, színmélység). *A végső kimeneti képformátum (pl. PNG vs. LVGL nyers formátum) és fájlnévkonvenció konfigurálható/cserélhető legyen a rádió specifikációjának beérkezésekor.*
- Vizuális előnézet a táblázatban.

### E. Háttérben futó `META Manager` (`Find META URL`)
- Kijelölt állomások vagy a teljes lista elemzése (`Analyse selected stations`, `Analyse entire playlist`).
- **Háttér-feladatkezelés (Job Runner):**
  - Párhuzamosított worker pool (pl. 8–10 egyidejű kapcsolat), állítható timeoutokkal.
  - A folyamat a Go szerveren fut, így a böngészőfül bezárása vagy frissítése esetén sem szakad meg; az újracsatlakozó UI SSE/WebSocketen át folytatja az állapot követését.
- **Elemzési stratégia (egyenként állomásonként):**
  1. **Közvetlen stream olvasás (nyers TCP/HTTP):**
     - Szabványos HTTP/HTTPS és `ICY 200 OK` válaszok kezelése, nem-böngészős `User-Agent` használata.
     - `Icy-MetaData: 1` fejléc küldése -> `icy-metaint` intervallum alapján a `StreamTitle` kiolvasása.
     - Ogg konténer (`OggS`) esetén VorbisComment / FLAC tagek kiolvasása.
  2. **Időzített újramérés (opcionális módok):**
     - Azonnali egyetlen minta, VAGY `3 minutes` / `5 minutes` várakozás utáni második mintavétel a beragadt/statikus számcímek kiszűrésére.
  3. **Icecast / Shoutcast státuszoldal keresése:**
     - Ha nincs beágyazott változó cím, a stream szerverén státuszoldal (`status-json.xsl`, `status.xsl` stb.) felderítése és a mountpoint párosítása.
  4. **Radio Browser fallback:**
     - Állomásnév szerinti keresés és max. 3 alternatív stream verzió ellenőrzése.
- **Eredmények kezelése a UI-on:**
  - Átlátható összehasonlító nézet (régi vs. talált érték, forrás típusa, pontos egyezés jelölése).
  - `Select exact matches`, `Clear selection`, `Apply`, `Undo`.

---

## 4. Javasolt fejlesztési ütemterv

### 1. Fázis (Azonnal elkezdhető, rádió-független)
1. Projektstruktúra felállítása (Go backend + SPA frontend + `Dockerfile` + `MockRadioClient`).
2. `FusionBeat V3` TSV parser, validátor, `Open`/`Merge`/`Save`, táblázatos UI és `Undo`.
3. Nyers `ICY` / `Ogg` / `Icecast` META elemző motor + háttér-job rendszer + SSE/WebSocket progress.
4. `Radio Browser` kereső és `MyOnlineRadio` ID kereső integrálása.
5. Logókereső + letöltő + átméretező modul váz (minden kész, csak a célformátum paraméterezendő).

### 2. Fázis (A rádió specifikációjának beérkezése után)
1. `Esp32RadioClient` implementálása a `RadioClient` interfészre (`Read from radio`, `Write to radio`, esetleges lejátszás-szüneteltetés/újratöltés, árva logók takarítása).
2. `Logo options` végső kimeneti formátumának és elnevezési szabályának véglegesítése.
3. Éles tesztelés fizikai FusionBeat hardveren, hibakezelés finomhangolása, majd PR összeállítása.