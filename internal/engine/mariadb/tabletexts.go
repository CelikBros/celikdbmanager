package mariadb

import "github.com/CelikBros/celikdbmanager/internal/engine"

// tableTexts are the texts of the structure forms and of a structure change's
// notes (tables.go), in every language.
var tableTexts = engine.Texts{
	"en": {
		"mariadb.table.engine":          "Storage engine",
		"mariadb.table.collation":       "Collation",
		"mariadb.table.server_default":  "The server's default",
		"mariadb.column.unsigned":       "Unsigned",
		"mariadb.column.auto_increment": "Numbered by the server",
		"mariadb.column.collation":      "Collation",
		"mariadb.column.table_default":  "The table's default",
		"mariadb.index.kind":            "Kind of index",
		"mariadb.index.kind.plain":      "Ordinary",
		"mariadb.index.kind.fulltext":   "Full-text",
		"mariadb.index.kind.spatial":    "Spatial",

		"mariadb.table.note.copies":        "The server chooses how to make this change: it may copy the whole table, and writing to the table may wait until the change ends.",
		"mariadb.table.note.lossy":         "The column's new type may not hold every value as it is: a value that does not fit stops the whole change.",
		"mariadb.table.note.checks_rows":   "Every row is checked; if one does not meet the new rule, nothing is changed.",
		"mariadb.table.note.drops_with":    "The column is taken out of the table's indexes; an index left without columns is dropped.",
		"mariadb.table.note.empties":       "Every row of the table is removed.",
		"mariadb.table.note.drops":         "The table and every row of it are removed.",
		"mariadb.table.note.collation_new": "Only the default for new columns changes; the columns the table has keep their collation.",
		"mariadb.table.note.commits":       "The change is one statement: it is made whole or not at all, and once made it cannot be undone.",
	},
	"tr": {
		"mariadb.table.engine":          "Depolama motoru",
		"mariadb.table.collation":       "Karşılaştırma düzeni",
		"mariadb.table.server_default":  "Sunucunun varsayılanı",
		"mariadb.column.unsigned":       "İşaretsiz",
		"mariadb.column.auto_increment": "Sunucu numaralandırır",
		"mariadb.column.collation":      "Karşılaştırma düzeni",
		"mariadb.column.table_default":  "Tablonun varsayılanı",
		"mariadb.index.kind":            "Dizin türü",
		"mariadb.index.kind.plain":      "Sıradan",
		"mariadb.index.kind.fulltext":   "Tam metin",
		"mariadb.index.kind.spatial":    "Uzamsal",

		"mariadb.table.note.copies":        "Bu değişikliğin nasıl yapılacağını sunucu seçer: tablonun tamamını kopyalayabilir ve tabloya yazma, değişiklik bitene kadar bekleyebilir.",
		"mariadb.table.note.lossy":         "Sütunun yeni türü her değeri olduğu gibi tutamayabilir: sığmayan bir değer değişikliğin tamamını durdurur.",
		"mariadb.table.note.checks_rows":   "Her satır denetlenir; biri yeni kurala uymazsa hiçbir şey değişmez.",
		"mariadb.table.note.drops_with":    "Sütun tablonun dizinlerinden çıkarılır; sütunu kalmayan bir dizin kaldırılır.",
		"mariadb.table.note.empties":       "Tablonun bütün satırları silinir.",
		"mariadb.table.note.drops":         "Tablo bütün satırlarıyla kaldırılır.",
		"mariadb.table.note.collation_new": "Yalnızca yeni sütunların varsayılanı değişir; tablodaki sütunlar kendi karşılaştırma düzenlerini korur.",
		"mariadb.table.note.commits":       "Değişiklik tek bir komuttur: ya bütünüyle yapılır ya hiç yapılmaz; yapıldıktan sonra geri alınamaz.",
	},
}

func withTableTexts(texts engine.Texts) engine.Texts {
	for lang, entries := range tableTexts {
		if texts[lang] == nil {
			texts[lang] = map[engine.Text]string{}
		}
		for k, v := range entries {
			texts[lang][k] = v
		}
	}
	return texts
}
