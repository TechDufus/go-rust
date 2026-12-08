use icu_locale_core::{langid, locale, Locale};

fn main() {
    let l: Locale = "EN-latn-us-u-ca-buddhist".parse().unwrap();
    println!("{}", l);
    println!("{} {:?} {:?}", l.id.language, l.id.script.map(|s| s.to_string()), l.id.region.map(|r| r.to_string()));
    let id = langid!("de-AT");
    println!("{} {}", id, locale!("ja-JP") == "ja-JP".parse::<Locale>().unwrap());
    println!("{:?}", "x".parse::<Locale>().is_err());
}
