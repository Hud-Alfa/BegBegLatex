# Installing BegBegLatex on macOS

Requires macOS 11 or later (Apple Silicon and Intel, one universal build).

1. Unzip `BegBegLatex-mac.zip` (double-click it in Finder).
2. Drag `BegBegLatex.app` into `/Applications`.
3. First launch: the app is not signed or notarized, so Gatekeeper blocks a normal double-click. Right-click (or Control-click) the app, choose **Open**, then **Open** again in the dialog. You only do this once.
   If macOS offers no Open button, run this once in Terminal and open the app normally:
   ```
   xattr -dr com.apple.quarantine /Applications/BegBegLatex.app
   ```
   On recent macOS versions you may instead need **System Settings > Privacy & Security > Open Anyway**.
4. The app has no Dock icon and no window of its own. It starts a local server on 127.0.0.1 and opens the editor in your default browser. Opening the app again brings up the already running instance.

## First compile

The first compile downloads the Tectonic engine (about 22 MB) into `~/Library/Application Support/BegBegLatex/engine/`, with progress shown in the UI. Needs an internet connection once. LaTeX packages are downloaded on demand by Tectonic the first time a document uses them and are cached afterwards, so the first compile of a new document type is slower.

## Quitting

There is no Dock icon, so quit from Activity Monitor: select `BegBegLatex` and press the stop button, or run `pkill BegBegLatex` in Terminal. Closing the browser tab does not stop the app.

## Where things live

- Projects: `~/Documents/BegBegLatex/<project>/` (plain folders; internal metadata in a hidden `.begbeg` folder inside each).
- App data and the engine: `~/Library/Application Support/BegBegLatex/`.
- Tectonic's package cache: `~/Library/Caches/Tectonic` (unverified, taken from memory of Tectonic's defaults; check with `ls ~/Library/Caches`).

## Uninstall

Quit the app, then delete:

- `/Applications/BegBegLatex.app`
- `~/Library/Application Support/BegBegLatex`
- `~/Library/Caches/Tectonic` (unverified path, see above)

Your projects in `~/Documents/BegBegLatex` are not touched; delete them yourself if you want them gone.

---

# macOS'a BegBegLatex kurulumu

macOS 11 veya üstü gerekir (Apple Silicon ve Intel için tek universal sürüm).

1. `BegBegLatex-mac.zip` dosyasını açın (Finder'da çift tıklayın).
2. `BegBegLatex.app` dosyasını `/Applications` klasörüne sürükleyin.
3. İlk açılış: uygulama imzalı ve notarize edilmemiş olduğu için Gatekeeper normal çift tıklamayı engeller. Uygulamaya sağ tıklayın (veya Control + tıklayın), **Aç**'ı seçin, açılan pencerede tekrar **Aç**'a basın. Bu işlem yalnızca bir kez gerekir.
   Aç düğmesi çıkmazsa Terminal'de bir kez şunu çalıştırın, sonra uygulamayı normal açın:
   ```
   xattr -dr com.apple.quarantine /Applications/BegBegLatex.app
   ```
   Yeni macOS sürümlerinde bunun yerine **Sistem Ayarları > Gizlilik ve Güvenlik > Yine de Aç** gerekebilir.
4. Uygulamanın Dock simgesi ve kendi penceresi yoktur. 127.0.0.1 üzerinde yerel bir sunucu başlatır ve editörü varsayılan tarayıcınızda açar. Uygulamayı yeniden açarsanız çalışan örnek öne getirilir.

## İlk derleme

İlk derlemede Tectonic motoru (yaklaşık 22 MB) `~/Library/Application Support/BegBegLatex/engine/` altına indirilir; ilerleme arayüzde görünür. Bir kez internet bağlantısı gerekir. LaTeX paketleri, bir belge ilk kez kullandığında Tectonic tarafından indirilir ve sonra önbellekten gelir; bu yüzden yeni türde bir belgenin ilk derlemesi daha yavaştır.

## Kapatma

Dock simgesi olmadığı için Etkinlik Monitörü'nden kapatın: `BegBegLatex` işlemini seçip durdur düğmesine basın veya Terminal'de `pkill BegBegLatex` çalıştırın. Tarayıcı sekmesini kapatmak uygulamayı durdurmaz.

## Dosyalar nerede

- Projeler: `~/Documents/BegBegLatex/<proje>/` (düz klasörler; iç meta veri her projedeki gizli `.begbeg` klasöründedir).
- Uygulama verisi ve motor: `~/Library/Application Support/BegBegLatex/`.
- Tectonic paket önbelleği: `~/Library/Caches/Tectonic` (doğrulanmadı; Tectonic'in varsayılanları hatırlanarak yazıldı, `ls ~/Library/Caches` ile kontrol edin).

## Kaldırma

Uygulamayı kapatın, sonra şunları silin:

- `/Applications/BegBegLatex.app`
- `~/Library/Application Support/BegBegLatex`
- `~/Library/Caches/Tectonic` (doğrulanmamış yol, yukarıya bakın)

`~/Documents/BegBegLatex` altındaki projelerinize dokunulmaz; istemiyorsanız kendiniz silin.
