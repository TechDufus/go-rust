use icu_properties::props::{Alphabetic, BidiClass, GeneralCategory, Script, WhiteSpace};
use icu_properties::{CodePointMapData, CodePointSetData};

fn main() {
    let gc = CodePointMapData::<GeneralCategory>::new();
    for c in ['a', 'Z', '1', ' ', '\u{3042}', '!'] {
        println!("{:?} {:?}", c, gc.get(c));
    }
    let sc = CodePointMapData::<Script>::new();
    println!("{:?} {:?}", sc.get('a'), sc.get('\u{3042}'));
    let bidi = CodePointMapData::<BidiClass>::new();
    println!("{:?} {:?}", bidi.get('a'), bidi.get('\u{5d0}'));
    let alpha = CodePointSetData::new::<Alphabetic>();
    let ws = CodePointSetData::new::<WhiteSpace>();
    println!("{} {} {} {}", alpha.contains('x'), alpha.contains('3'), ws.contains(' '), ws.contains('x'));
}
