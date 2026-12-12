package postgres

import "github.com/CelikBros/celikdbmanager/internal/engine"

// tableTexts are the texts of the structure forms and of a structure change's
// notes (tables.go), in every language.
var tableTexts = engine.Texts{
	"en": {
		"postgresql.table.unlogged":             "Unlogged",
		"postgresql.table.unlogged.help":        "The table's changes are not written to the server's log: faster, but the table is emptied after a crash and is not copied to standby servers.",
		"postgresql.column.identity":            "Numbered by the server",
		"postgresql.column.identity.none":       "No",
		"postgresql.column.identity.always":     "Always (a value given is refused)",
		"postgresql.column.identity.by_default": "When no value is given",
		"postgresql.index.method":               "Index method",

		"postgresql.table.note.rewrite":       "This change rewrites the whole table; on a large table it takes time.",
		"postgresql.table.note.locks_out":     "While this change runs, no one else can read or write the table.",
		"postgresql.table.note.blocks_writes": "While this change runs, no one else can write to the table; reading goes on.",
		"postgresql.table.note.lossy":         "The column's new type may not hold every value as it is: values may be changed or cut, and a value that cannot be converted stops the whole change.",
		"postgresql.table.note.checks_rows":   "Every row is checked; if one does not meet the new rule, nothing is changed.",
		"postgresql.table.note.drops_with":    "The indexes and constraints of the table that use only this column are dropped with it; where something else uses it, nothing is changed.",
		"postgresql.table.note.default_fills": "Every row gets the new value; where the value is not a constant, the whole table is rewritten.",
		"postgresql.table.note.empties":       "Every row of the table is removed.",
		"postgresql.table.note.drops":         "The table and every row of it are removed; where another object uses the table, nothing is changed.",
	},
	"tr": {
		"postgresql.table.unlogged":             "Günlüksüz",
		"postgresql.table.unlogged.help":        "Tablonun değişiklikleri sunucunun günlüğüne yazılmaz: daha hızlıdır, ama sunucu çökünce tablo boşalır ve yedek sunuculara kopyalanmaz.",
		"postgresql.column.identity":            "Sunucu numaralandırır",
		"postgresql.column.identity.none":       "Hayır",
		"postgresql.column.identity.always":     "Her zaman (verilen değer reddedilir)",
		"postgresql.column.identity.by_default": "Değer verilmediğinde",
		"postgresql.index.method":               "Dizin yöntemi",

		"postgresql.table.note.rewrite":       "Bu değişiklik tablonun tamamını yeniden yazar; büyük bir tabloda zaman alır.",
		"postgresql.table.note.locks_out":     "Bu değişiklik çalışırken tabloyu başka kimse okuyamaz ve yazamaz.",
		"postgresql.table.note.blocks_writes": "Bu değişiklik çalışırken tabloya başka kimse yazamaz; okuma sürer.",
		"postgresql.table.note.lossy":         "Sütunun yeni türü her değeri olduğu gibi tutamayabilir: değerler değişebilir ya da kısalabilir; dönüştürülemeyen bir değer değişikliğin tamamını durdurur.",
		"postgresql.table.note.checks_rows":   "Her satır denetlenir; biri yeni kurala uymazsa hiçbir şey değişmez.",
		"postgresql.table.note.drops_with":    "Tablonun yalnızca bu sütunu kullanan dizinleri ve kısıtları onunla birlikte kaldırılır; onu başka bir şey kullanıyorsa hiçbir şey değişmez.",
		"postgresql.table.note.default_fills": "Her satır yeni değeri alır; değer sabit değilse tablonun tamamı yeniden yazılır.",
		"postgresql.table.note.empties":       "Tablonun bütün satırları silinir.",
		"postgresql.table.note.drops":         "Tablo bütün satırlarıyla kaldırılır; tabloyu başka bir nesne kullanıyorsa hiçbir şey değişmez.",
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
