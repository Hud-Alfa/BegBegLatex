# BegBegLatex

A local LaTeX editor with an Overleaf-style interface, built for one person on a Mac. The editor runs in your browser, but everything (projects, compiler, PDF) stays on your machine.

The main point: **it recompiles on every change, with no compile time limit**, however large the project gets. While you type it does a quick single pass. When you stop, it does a full pass with the bibliography and cross-references. If a change arrives mid-compile, it is compiled right after, so no edit is skipped. On errors the last good PDF stays on screen.

[Türkçe aşağıda](#türkçe)

## Using it on a Mac

1. Download `BegBegLatex-mac.zip` and double-click it. You get `BegBegLatex.app`. Move it to `Applications`.
2. The first time, right-click the app and choose **Open**, then **Open** again. The app is not signed with an Apple certificate, so a plain double-click is refused once. If macOS still blocks it, run this in Terminal:
   ```sh
   xattr -dr com.apple.quarantine /Applications/BegBegLatex.app
   ```
3. The app opens in your browser. If Google Chrome is installed it opens in its own window, without tabs. There is no Dock icon: quit from **Menu → Quit BegBegLatex**. The app also exits on its own two minutes after you close the page.
4. On the first compile the TeX engine (Tectonic, about 22 MB) is downloaded once. LaTeX packages are then downloaded only when a document uses them and are kept for next time. An internet connection is needed only the first time a package is used.

If you already have MacTeX or BasicTeX installed, you can switch the project's engine to `latexmk` (pdfLaTeX, XeLaTeX or LuaLaTeX) in project settings.

| What | Where |
|---|---|
| Projects (plain folders) | `~/Documents/BegBegLatex/` |
| Settings, engine, logs | `~/Library/Application Support/BegBegLatex/` |
| Downloaded TeX packages | Tectonic cache, see [docs/INSTALL-mac.md](docs/INSTALL-mac.md) |

To uninstall, delete the app and the two folders above. Your projects are in `Documents`; keep them if you want them.

More detail, including troubleshooting: [docs/INSTALL-mac.md](docs/INSTALL-mac.md).

## Development

Requirements: Go 1.27, Node.js 24, and on Windows, Docker Desktop (see below).

```sh
npm install
npm run build                 # builds the web UI into web/dist (embedded into the Go binary)
npm test                      # UI unit tests (vitest)
```

Run Go commands through `scripts/go-docker.sh`. It runs them in a `golang:1.27` Linux container. On Windows this is required: Smart App Control blocks the unsigned executables Go produces, including test binaries.

```sh
bash scripts/go-docker.sh go test ./...
CGO_ENABLED=1 bash scripts/go-docker.sh go test -race ./internal/compile/...
PORTS="-p 127.0.0.1:8090:8090" bash scripts/go-docker.sh go run ./cmd/begbeglatex --listen 0.0.0.0:8090 --no-browser
```

The last command prints a one-time URL (`http://127.0.0.1:8090/#n=...`). Open it within 60 seconds; the code in it works once and is then exchanged for a session token kept only in that browser tab.

On macOS or Linux, plain `go test ./...` and `go run ./cmd/begbeglatex` work directly.

### Packaging

```sh
npm run package:mac           # release/BegBegLatex-mac.zip (universal: Apple Silicon + Intel)
npm run package:win           # release/BegBegLatex-windows.zip
```

The Mac build is cross-compiled from any OS. No Mac is needed to produce it. The two architectures are merged into one universal binary by `scripts/mkfat.mjs`.

### Layout

```
cmd/begbeglatex/     entry point: local server, browser launch, single instance
internal/compile/    continuous compile scheduler, tectonic/latexmk runners, log and SyncTeX parsers
internal/engine/     tectonic download and latexmk detection
internal/project/    projects, files, templates, zip import/export
internal/server/     HTTP API, SSE events, auth
src/renderer/        web UI (CodeMirror 6, pdf.js, KaTeX)
docs/                architecture contract, palette, install notes
```

Architecture and API: [docs/CONTRACT.md](docs/CONTRACT.md).

## Known limitations

- **First compile is slow.** Tectonic downloads the LaTeX packages a document needs the first time it sees them: about 100 s for the bundled templates on a fresh install (measured in a Linux container on an i5-12500H). After that, a fast pass takes about 0.45 s and a full pass about 0.6 s for the same templates.
- **Tectonic can read files outside the project.** Even in its untrusted mode, Tectonic 0.17 reads absolute paths such as `\input{/etc/hostname}`. A `.tex` file from someone else could copy one of your files into the PDF; it only leaks if you send that PDF back. For projects you don't trust, install MacTeX or BasicTeX and set the project's engine to `latexmk`, which runs with `openin_any=p` and refuses such paths.
- **Wrapper file names.** In draft mode, focus mode, and fast passes that reuse a previous `.aux`, Tectonic compiles through a hidden wrapper. `\jobname` stays `main`, but the log, PDF and SyncTeX files in `.begbeg/build` are named `.~begbeg-main.*`.
- **Not tested on a real Mac.** The Mac build is cross-compiled and checked structurally (universal binary, bundle, zip modes). Gatekeeper prompts, the Chrome app window and the idle auto-exit have not been tried on macOS.

## Not included

These need a server or a third-party account, so they are out of scope for a local single-user app: real-time collaboration, share links, chat, Dropbox sync, Zotero and Mendeley account linking (import a `.bib` file instead), and AI writing assistants. Git (commit, push, pull) covers syncing with GitHub.

---

## Türkçe

Overleaf tarzı arayüzü olan, Mac'te tek kişinin kullandığı yerel bir LaTeX editörü. Editör tarayıcıda açılır, ama projeler, derleyici ve PDF senin bilgisayarında kalır.

Asıl amaç: **her değişiklikte, süre sınırı olmadan yeniden derlemek**, proje ne kadar büyürse büyüsün. Yazarken hızlı tek geçiş yapar. Durunca kaynakça ve referanslarla tam derleme yapar. Derleme sürerken gelen değişiklik hemen arkasından derlenir, böylece hiçbir değişiklik atlanmaz. Hata varsa son başarılı PDF ekranda kalır.

## Mac'te kullanım

1. `BegBegLatex-mac.zip` dosyasını indirip çift tıkla. `BegBegLatex.app` çıkar. Onu `Uygulamalar` (Applications) klasörüne taşı.
2. İlk seferde uygulamaya sağ tıklayıp **Aç**'ı seç, sonra tekrar **Aç** de. Uygulama Apple sertifikasıyla imzalı olmadığı için düz çift tıklama ilk seferde reddedilir. macOS yine engellerse Terminal'de şunu çalıştır:
   ```sh
   xattr -dr com.apple.quarantine /Applications/BegBegLatex.app
   ```
3. Uygulama tarayıcıda açılır. Google Chrome kuruluysa sekmesiz, kendi penceresinde açılır. Dock'ta simgesi yoktur: kapatmak için **Menu → Quit BegBegLatex**. Sayfayı kapattıktan iki dakika sonra uygulama kendiliğinden de kapanır.
4. İlk derlemede TeX motoru (Tectonic, yaklaşık 22 MB) bir kez indirilir. LaTeX paketleri yalnızca bir belge onları kullandığında iner ve sonraki seferler için saklanır. İnternet yalnızca bir paket ilk kez kullanılırken gerekir.

MacTeX veya BasicTeX zaten kuruluysa, proje ayarlarından motoru `latexmk` (pdfLaTeX, XeLaTeX veya LuaLaTeX) yapabilirsin.

| Ne | Nerede |
|---|---|
| Projeler (normal klasörler) | `~/Documents/BegBegLatex/` |
| Ayarlar, motor, loglar | `~/Library/Application Support/BegBegLatex/` |
| İndirilen TeX paketleri | Tectonic önbelleği, bkz. [docs/INSTALL-mac.md](docs/INSTALL-mac.md) |

Kaldırmak için uygulamayı ve yukarıdaki iki klasörü sil. Projelerin `Documents` (Belgeler) içinde. İstersen onları sakla.

Sorun giderme dahil ayrıntılar: [docs/INSTALL-mac.md](docs/INSTALL-mac.md).

## Geliştirme

Gerekenler: Go 1.27, Node.js 24 ve Windows'ta Docker Desktop (aşağıya bak).

```sh
npm install
npm run build                 # web arayüzünü web/dist'e derler (Go programına gömülür)
npm test                      # arayüz birim testleri (vitest)
```

Go komutlarını `scripts/go-docker.sh` üzerinden çalıştır. Script bunları `golang:1.27` Linux container'ında çalıştırır. Windows'ta bu zorunlu: Smart App Control, Go'nun ürettiği imzasız programları, test programları dahil, engelliyor.

```sh
bash scripts/go-docker.sh go test ./...
CGO_ENABLED=1 bash scripts/go-docker.sh go test -race ./internal/compile/...
PORTS="-p 127.0.0.1:8090:8090" bash scripts/go-docker.sh go run ./cmd/begbeglatex --listen 0.0.0.0:8090 --no-browser
```

Son komut tek kullanımlık bir adres yazdırır (`http://127.0.0.1:8090/#n=...`). Adresi 60 saniye içinde tarayıcıda aç. İçindeki kod yalnızca bir kez çalışır ve yalnızca o sekmede tutulan bir oturum anahtarıyla değiştirilir.

macOS veya Linux'ta doğrudan `go test ./...` ve `go run ./cmd/begbeglatex` çalışır.

### Paketleme

```sh
npm run package:mac           # release/BegBegLatex-mac.zip (universal: Apple Silicon + Intel)
npm run package:win           # release/BegBegLatex-windows.zip
```

Mac paketi herhangi bir işletim sisteminde üretilebilir, Mac gerekmez. İki mimari `scripts/mkfat.mjs` ile tek bir universal programda birleştirilir.

## Bilinen sınırlar

- **İlk derleme yavaştır.** Tectonic, bir belgenin ihtiyaç duyduğu LaTeX paketlerini ilk gördüğünde indirir. Hazır şablonlar için temiz kurulumda bu yaklaşık 100 sn sürer (i5-12500H üzerinde Linux container'ında ölçüldü). Sonrasında aynı şablonlar için hızlı geçiş yaklaşık 0,45 sn, tam derleme yaklaşık 0,6 sn sürer.
- **Tectonic proje dışındaki dosyaları okuyabilir.** Tectonic 0.17 güvenilmeyen modda bile `\input{/etc/hostname}` gibi mutlak yolları okuyor. Başkasından gelen bir `.tex` dosyası senin bir dosyanı PDF'in içine kopyalayabilir. Bu ancak o PDF'i geri gönderirsen dışarı çıkar. Güvenmediğin projeler için MacTeX veya BasicTeX kur ve projenin motorunu `latexmk` yap. latexmk `openin_any=p` ile çalışır ve bu yolları reddeder.
- **Ara dosya adları.** Taslak modunda, odak modunda ve önceki `.aux` dosyasını kullanan hızlı geçişlerde Tectonic gizli bir ara dosya üzerinden derler. `\jobname` yine `main` olur, ama `.begbeg/build` içindeki log, PDF ve SyncTeX dosyalarının adı `.~begbeg-main.*` olur.
- **Gerçek bir Mac'te denenmedi.** Mac sürümü başka bir sistemde derlendi ve yapısı kontrol edildi (universal program, uygulama paketi, zip izinleri). Gatekeeper uyarıları, Chrome uygulama penceresi ve boşta kendiliğinden kapanma macOS'ta denenmedi.

## Dahil olmayanlar

Şunlar sunucu veya üçüncü taraf hesabı gerektirdiği için yerel ve tek kişilik bir uygulamanın kapsamı dışında: gerçek zamanlı ortak düzenleme, paylaşım linki, sohbet, Dropbox senkronizasyonu, Zotero ve Mendeley hesap bağlantısı (bunun yerine `.bib` dosyası içe aktarılır) ve yapay zeka yazım yardımcıları. GitHub ile senkronizasyonu Git (commit, push, pull) karşılar.
