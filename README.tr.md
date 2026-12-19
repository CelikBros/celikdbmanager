# CelikDBManager

Bir veritabanı yönetim aracı: Go ile yazılmış, web ekranları içinde gelen tek bir program.
Bugün PostgreSQL ve MariaDB veritabanlarını yönetir; her motorun kendi sürücüsü vardır ve
ekranlar her motor için o motorda olanı gösterir.

**Durum: dördüncü beta, `v0.1.0-beta.4`.** Bu bir beta sürümüdür: kopyası elinizde olan
verilerde kullanın. Nelerin denendiği, nelerin denenmediği ve bilinip bırakılan kusurlar
sürümle birlikte yayımlanan sürüm notlarında yazılıdır:
`docs/RELEASE-NOTES-v0.1.0-beta.4.md` (İngilizce).

## Ne yapar

- Solda sunucudaki nesnelerin ağacı, bir tablonun parçalarına kadar; sağda açık her nesne
  için sekmeli bir düzenleyici; yoğun bir veri tablosu.
- Bir tabloyu sayfa sayfa okuma, sıralama ve süzme; satır ekleme, değiştirme ve silme.
- Tablo, sütun, kısıt, dizin, görünüm, fonksiyon, yordam ve tetikleyici oluşturma,
  değiştirme ve silme.
- Süre ve satır sınırı altında çalışan bir SQL konsolu; çalışan sorguların listesi ve
  durdurma.
- Her değişiklik çalışmadan önce SQL olarak gösterilir; gösterilen SQL, çalışan SQL'dir.
  Veri silen bir işlem önce aracın kendi penceresinde sorar.
- Bir veritabanını ya da seçilen tablolarını bir SQL dosyasına dışa aktarma, bir SQL
  dosyasını aynı motordaki bir veritabanına içe aktarma; ikisini de programın çalıştığı
  bilgisayardaki, motorun kendi istemci programı yapar. İçe aktarılacak dosya önce
  incelenir; içinde ne olduğu ve neyin çalışacağı gösterilir, çalıştırmadan önce de aracın
  kendi onay penceresinde onay istenir. İki sınırı vardır. Sürümle gelen servis olarak
  kurulduğunda araç başka hiçbir programı başlatamaz: orada dışa ve içe aktarma reddedilir
  ve ekran bunu söyler; bu ikisini kullanmak için programı doğrudan başlatın. CelikPanel
  içinde araç ikisini de sunmaz.

Her motorun sürücüsünün her özellik için verdiği yanıt, sürücülerden üretilen
[docs/FEATURES.md](docs/FEATURES.md) dosyasındadır (İngilizce). Sürücüler PostgreSQL 16, 17
ve 18 ile MariaDB 10.11 ve 11.8 üzerinde, Debian 13 ve Ubuntu 24.04'te, sistemlerin kendi
paketleriyle kanıtlanmıştır (PostgreSQL 18, PostgreSQL'in kendi paket deposundan). Araç MySQL üzerinde hiç çalıştırılmamıştır.

## İki çalışma biçimi

- **Tek başına.** Kişi programı başlatır, aynı bilgisayardaki tarayıcıda açar
  (`localhost:8480`), programın parolasını seçer ve bağlantılarını ekler. Bağlantıların
  parolaları, bu paroladan üretilen bir anahtarla şifrelenerek saklanır. Araç veritabanına
  kişinin kendi veritabanı kullanıcısıyla girer ve daha fazlasını istemez.
- **CelikPanel içinde.** Programı panel başlatır ve kişileri panel içeri alır; program
  orada hiçbir parola saklamaz.

## Nasıl edinilir

Bir sürüm; amd64 üzerinde Linux için bir arşiv, sağlama toplamı, bir bildirim dosyası ve
sahibin bu dosya üzerindeki imzasından oluşur. Kurmadan önce imzayı ve arşivi
`release/signing-key.pem` içindeki açık anahtarla doğrulayın; nasıl doğrulanacağı ve
programın hizmet olarak nasıl kurulacağı [release/RELEASE.md](release/RELEASE.md)
dosyasında yazılıdır (İngilizce). Program kendini güncellemez.

Tasarım [docs/DRIVER-MODEL.md](docs/DRIVER-MODEL.md) dosyasında yazılıdır (İngilizce).

English: [README.md](README.md)

## Lisans

Kaynak kodu herkese açıktır; lisans bir açık kaynak lisansı değildir. Aracı şirketler dahil
herkes ücretsiz kullanabilir ve değiştirilmemiş kopyasını ücretsiz dağıtabilir. Araç
değiştirilemez, kodları başka yerde kullanılamaz ve satılamaz. Koşullar için
bkz. [LICENSE](LICENSE) (İngilizce).
