use icu_properties::props::{
    Alphabetic, EastAsianWidth, Emoji, GeneralCategory, GeneralCategoryGroup, LineBreak, Lowercase, NumericType,
    Script, Uppercase, XidStart,
};
use icu_properties::{CodePointMapData, CodePointSetData, PropertyNamesLong, PropertyNamesShort, PropertyParser};

fn main() {
    let gc = CodePointMapData::<GeneralCategory>::new();
    for c in ['a', 'A', '5', '$', '\u{20AC}', '\u{0301}', '\u{1F600}', '\u{200B}', '\u{E000}'] {
        println!("U+{:04X} {:?}", c as u32, gc.get(c));
    }
    println!("{}", GeneralCategoryGroup::Letter.contains(gc.get('q')));
    println!("{}", GeneralCategoryGroup::Number.contains(gc.get('q')));
    let script = CodePointMapData::<Script>::new();
    for c in ['a', '\u{0416}', '\u{05D0}', '\u{4E2D}', '\u{0905}', '\u{3042}', '\u{30A2}', '1'] {
        println!("U+{:04X} {:?}", c as u32, script.get(c));
    }
    let ea = CodePointMapData::<EastAsianWidth>::new();
    println!("{:?} {:?} {:?}", ea.get('a'), ea.get('\u{4E2D}'), ea.get('\u{FF21}'));
    let lb = CodePointMapData::<LineBreak>::new();
    println!("{:?} {:?} {:?}", lb.get(' '), lb.get('\n'), lb.get('-'));
    let nt = CodePointMapData::<NumericType>::new();
    println!("{:?} {:?} {:?}", nt.get('7'), nt.get('\u{00BD}'), nt.get('x'));

    let upper = CodePointSetData::new::<Uppercase>();
    let lower = CodePointSetData::new::<Lowercase>();
    let alpha = CodePointSetData::new::<Alphabetic>();
    let emoji = CodePointSetData::new::<Emoji>();
    let xid = CodePointSetData::new::<XidStart>();
    for c in ['a', 'Q', '9', '\u{1F600}', '\u{00DF}', '_'] {
        println!("{:?} up={} lo={} al={} em={} xid={}", c, upper.contains(c), lower.contains(c), alpha.contains(c), emoji.contains(c), xid.contains(c));
    }
    println!("{}", upper.iter_ranges().take(3).map(|r| format!("{:X}-{:X}", r.start(), r.end())).collect::<Vec<_>>().join(","));
    println!("{}", emoji.iter_ranges().count() > 10);
    let names = PropertyNamesLong::<Script>::new();
    let short = PropertyNamesShort::<Script>::new();
    println!("{:?} {:?} {:?}", names.get(Script::Latin), short.get(Script::Latin), names.get(Script::Han));
    let gcn = PropertyNamesLong::<GeneralCategory>::new();
    println!("{:?}", gcn.get(GeneralCategory::UppercaseLetter));
    let parser = PropertyParser::<Script>::new();
    println!("{:?} {:?} {:?}", parser.get_strict("Latn"), parser.get_loose("cyrillic"), parser.get_strict("Nope"));
}
