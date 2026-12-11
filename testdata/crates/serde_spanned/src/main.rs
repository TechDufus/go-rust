use serde_spanned::Spanned;

fn find_word<'a>(src: &'a str, word: &str) -> Option<Spanned<&'a str>> {
    let start = src.find(word)?;
    Some(Spanned::new(start..start + word.len(), &src[start..start + word.len()]))
}

fn main() {
    let src = "let answer = 42; // spans";
    let ident = find_word(src, "answer").unwrap();
    println!("{:?} {:?}", ident.span(), ident.get_ref());
    println!("{}", &src[ident.span()]);
    let num = Spanned::new(13..15, 42u32);
    println!("{} {:?}", num.get_ref() + 1, num.span());
    println!("{}", num.span().len());

    let mut s = Spanned::new(0..3, String::from("abc"));
    s.get_mut().push_str("def");
    println!("{:?}", s);
    println!("{}", s.get_ref().len());
    println!("{:?}", s.clone().into_inner());
    println!("{}", s == Spanned::new(100..103, "abcdef".to_string()));
    println!("{}", s < Spanned::new(0..3, "abcdeg".to_string()));
    println!("{:?}", Spanned::new(1..2, 3).cmp(&Spanned::new(5..6, 3)));
    let mut set = std::collections::BTreeSet::new();
    set.insert(Spanned::new(0..1, 5));
    set.insert(Spanned::new(4..5, 2));
    set.insert(Spanned::new(9..10, 5));
    println!("{:?}", set.iter().map(|s| (*s.get_ref(), s.span())).collect::<Vec<_>>());
    let words: Vec<Spanned<&str>> = src
        .split(' ')
        .scan(0, |pos, w| {
            let start = *pos;
            *pos += w.len() + 1;
            Some(Spanned::new(start..start + w.len(), w))
        })
        .collect();
    for w in &words {
        println!("{:?} {}", w.span(), w.get_ref());
    }
}
