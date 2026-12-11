// `Chars::as_str` / `CharIndices::as_str` give the rest of the string after
// the items already taken, also when the iterator is a struct field
// (clap_lex ShortFlags).
struct Flags<'s> {
    rest: std::str::CharIndices<'s>,
}

impl<'s> Flags<'s> {
    fn next_flag(&mut self) -> Option<char> {
        self.rest.next().map(|(_, c)| c)
    }
    fn is_number(&self) -> bool {
        self.rest.as_str().parse::<f64>().is_ok()
    }
}

fn main() {
    let mut f = Flags { rest: "x-1.5é".char_indices() };
    println!("{:?} {:?} {}", f.next_flag(), f.rest.as_str(), f.is_number());
    f.next_flag();
    println!("{:?} {}", f.rest.as_str(), f.is_number());
    let mut c = "añb".chars();
    c.next();
    println!("{:?}", c.as_str());
    let mut ci = "héllo".char_indices();
    ci.next();
    ci.next();
    println!("{:?} {:?}", ci.as_str(), ci.next());
}
