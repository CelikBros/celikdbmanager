package mariadb

import "github.com/CelikBros/celikdbmanager/internal/engine"

func (Driver) Texts() engine.Texts {
	return engine.Texts{
		"en": {
			"mariadb.level.database":   "Database",
			"mariadb.form.via":         "Connect through",
			"mariadb.form.via.network": "The network",
			"mariadb.form.via.socket":  "A socket on this machine",
			"mariadb.form.host":        "Host",
			"mariadb.form.port":        "Port",
			"mariadb.form.socket":      "Socket file",
			"mariadb.form.socket.help": "The file the server listens on, as its socket setting names it.",
			"mariadb.form.tls":         "Protection of the connection",
			"mariadb.form.tls.help":    "Choose \"encrypted\" only for a server whose certificate you cannot have checked, and \"not protected\" only on a network you trust.",
			"mariadb.form.tls.verify":  "Encrypted, and the server's certificate is checked",
			"mariadb.form.tls.encrypt": "Encrypted, the certificate is not checked",
			"mariadb.form.tls.off":     "Not protected",
			"mariadb.form.user":        "User name",
			"mariadb.form.password":    "Password",

			"mariadb.column.ignored":      "Ignored",
			"mariadb.column.prefix":       "Prefix lengths",
			"mariadb.column.level":        "Level",
			"mariadb.column.match":        "Match",
			"mariadb.fact.engine":         "Storage engine",
			"mariadb.fact.row_format":     "Row format",
			"mariadb.fact.collation":      "Collation",
			"mariadb.fact.auto_increment": "Next automatic number",
			"mariadb.fact.definer":        "Definer",
			"mariadb.fact.security":       "Runs with the rights of",

			"mariadb.caution.invoker_view": "This view runs with the rights of the account that reads it, and another account wrote it: reading its rows runs that account's code with your rights.",
		},
		"tr": {
			"mariadb.level.database":   "Veritabanı",
			"mariadb.form.via":         "Bağlantı yolu",
			"mariadb.form.via.network": "Ağ üzerinden",
			"mariadb.form.via.socket":  "Bu makinedeki soket üzerinden",
			"mariadb.form.host":        "Sunucu",
			"mariadb.form.port":        "Port",
			"mariadb.form.socket":      "Soket dosyası",
			"mariadb.form.socket.help": "Sunucunun dinlediği dosya; sunucu ayarlarında socket olarak geçer.",
			"mariadb.form.tls":         "Bağlantının korunması",
			"mariadb.form.tls.help":    "\"Şifreli\" seçeneğini yalnızca sertifikası denetlenemeyen bir sunucu için, \"korumasız\" seçeneğini yalnızca güvendiğiniz bir ağda seçin.",
			"mariadb.form.tls.verify":  "Şifreli, sunucunun sertifikası denetlenir",
			"mariadb.form.tls.encrypt": "Şifreli, sertifika denetlenmez",
			"mariadb.form.tls.off":     "Korumasız",
			"mariadb.form.user":        "Kullanıcı adı",
			"mariadb.form.password":    "Parola",

			"mariadb.column.ignored":      "Yok sayılır",
			"mariadb.column.prefix":       "Ön ek uzunlukları",
			"mariadb.column.level":        "Düzey",
			"mariadb.column.match":        "Eşleşme",
			"mariadb.fact.engine":         "Depolama motoru",
			"mariadb.fact.row_format":     "Satır biçimi",
			"mariadb.fact.collation":      "Karşılaştırma düzeni",
			"mariadb.fact.auto_increment": "Sıradaki otomatik sayı",
			"mariadb.fact.definer":        "Tanımlayan",
			"mariadb.fact.security":       "Kimin yetkileriyle çalışır",

			"mariadb.caution.invoker_view": "Bu görünüm onu okuyan hesabın yetkileriyle çalışır ve onu başka bir hesap yazdı: satırlarını okumak o hesabın kodunu sizin yetkilerinizle çalıştırır.",
		},
	}
}
