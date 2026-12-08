use unicode_width::UnicodeWidthStr; fn main() { for s in ["abc", "日本語", "e\u{301}", "🦀 rust"] { println!("{} {}", s, s.width()); } }
