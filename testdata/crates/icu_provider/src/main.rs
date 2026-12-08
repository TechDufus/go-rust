use icu_locale_core::locale;
use icu_provider::prelude::*;

fn main() {
    let loc: DataLocale = (&locale!("en-US")).into();
    println!("{}", loc);
    let id = DataIdentifierBorrowed::for_locale(&loc);
    println!("{} {:?}", id.locale, id.marker_attributes.is_empty());
    let req = DataRequest { id, ..Default::default() };
    println!("{}", req.id.locale.is_unknown());
    println!("{}", DataLocale::default().is_unknown());
}
