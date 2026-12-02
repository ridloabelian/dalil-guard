package corpus

const schemaDDL = `
CREATE TABLE IF NOT EXISTS corpus_meta (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS corpus_sources (
	name TEXT PRIMARY KEY,
	version TEXT NOT NULL,
	url TEXT NOT NULL,
	sha256 TEXT NOT NULL,
	record_count INTEGER NOT NULL,
	attribution TEXT NOT NULL,
	synced_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS surahs (
	id INTEGER PRIMARY KEY,
	name_simple TEXT NOT NULL,
	name_arabic TEXT NOT NULL,
	verses_count INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS quran_ayahs (
	uri TEXT PRIMARY KEY,
	surah INTEGER NOT NULL,
	ayah INTEGER NOT NULL,
	text_uthmani TEXT NOT NULL,
	text_imlaei TEXT NOT NULL,
	text_norm_uthmani TEXT NOT NULL,
	text_norm_imlaei TEXT NOT NULL,
	sha256 TEXT NOT NULL,
	UNIQUE(surah, ayah)
);

CREATE VIRTUAL TABLE IF NOT EXISTS quran_fts USING fts5(
	uri UNINDEXED,
	text_norm_imlaei,
	text_norm_uthmani,
	tokenize = 'unicode61'
);

CREATE TABLE IF NOT EXISTS hadiths (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	uri TEXT NOT NULL,
	collection TEXT NOT NULL,
	hadith_number TEXT NOT NULL,
	arabic_number TEXT NOT NULL DEFAULT '',
	arabic_number_base TEXT NOT NULL DEFAULT '',
	book_number TEXT NOT NULL DEFAULT '',
	book_name TEXT NOT NULL DEFAULT '',
	text_arabic TEXT NOT NULL,
	text_en TEXT NOT NULL DEFAULT '',
	text_norm TEXT NOT NULL,
	grade TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_hadiths_col_num ON hadiths(collection, hadith_number);
CREATE INDEX IF NOT EXISTS idx_hadiths_col_arnum ON hadiths(collection, arabic_number);
CREATE INDEX IF NOT EXISTS idx_hadiths_col_arbase ON hadiths(collection, arabic_number_base);
CREATE INDEX IF NOT EXISTS idx_hadiths_uri ON hadiths(uri);

CREATE VIRTUAL TABLE IF NOT EXISTS hadiths_fts USING fts5(
	hadith_id UNINDEXED,
	uri UNINDEXED,
	collection UNINDEXED,
	text_norm,
	text_en,
	tokenize = 'unicode61'
);
`
