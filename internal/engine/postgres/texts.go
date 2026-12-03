package postgres

import "github.com/CelikBros/celikdbmanager/internal/engine"

func (Driver) Texts() engine.Texts {
	return engine.Texts{
		"en": {
			"postgresql.level.database":       "Database",
			"postgresql.level.schema":         "Schema",
			"postgresql.form.via":             "Connect through",
			"postgresql.form.via.network":     "The network",
			"postgresql.form.via.socket":      "A socket on this machine",
			"postgresql.form.host":            "Host",
			"postgresql.form.port":            "Port",
			"postgresql.form.socket_dir":      "Socket directory",
			"postgresql.form.socket_dir.help": "The directory the server keeps its socket in.",
			"postgresql.form.tls":             "Protection of the connection",
			"postgresql.form.tls.help":        "Choose \"encrypted\" only for a server whose certificate you cannot have checked, and \"not protected\" only on a network you trust.",
			"postgresql.form.tls.verify":      "Encrypted, and the server's certificate is checked",
			"postgresql.form.tls.encrypt":     "Encrypted, the certificate is not checked",
			"postgresql.form.tls.off":         "Not protected",
			"postgresql.form.user":            "User name",
			"postgresql.form.password":        "Password",
			"postgresql.form.database":        "First database",
			"postgresql.form.database.help":   "The database the sign-in is made to. The others are reached from the tree.",
		},
		"tr": {
			"postgresql.level.database":       "Veritabanı",
			"postgresql.level.schema":         "Şema",
			"postgresql.form.via":             "Bağlantı yolu",
			"postgresql.form.via.network":     "Ağ üzerinden",
			"postgresql.form.via.socket":      "Bu makinedeki soket üzerinden",
			"postgresql.form.host":            "Sunucu",
			"postgresql.form.port":            "Port",
			"postgresql.form.socket_dir":      "Soket klasörü",
			"postgresql.form.socket_dir.help": "Sunucunun soketini tuttuğu klasör.",
			"postgresql.form.tls":             "Bağlantının korunması",
			"postgresql.form.tls.help":        "\"Şifreli\" seçeneğini yalnızca sertifikası denetlenemeyen bir sunucu için, \"korumasız\" seçeneğini yalnızca güvendiğiniz bir ağda seçin.",
			"postgresql.form.tls.verify":      "Şifreli, sunucunun sertifikası denetlenir",
			"postgresql.form.tls.encrypt":     "Şifreli, sertifika denetlenmez",
			"postgresql.form.tls.off":         "Korumasız",
			"postgresql.form.user":            "Kullanıcı adı",
			"postgresql.form.password":        "Parola",
			"postgresql.form.database":        "İlk veritabanı",
			"postgresql.form.database.help":   "Girişin yapıldığı veritabanı. Diğerlerine ağaçtan ulaşılır.",
		},
	}
}
