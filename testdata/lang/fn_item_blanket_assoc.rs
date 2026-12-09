// syn's Peek shape: a fn item named like its token struct, passed where
// `T: Peek` is expected, with `impl<F: Copy + FnOnce(Marker) -> T, T: Tok>
// Peek for F { type Token = T; }`; `T::Token::f` is called and passed as
// a value. The second copy names the token struct `Box` (syn's token::Box),
// which must not be taken for std's Box.
mod comma {
    #![allow(non_snake_case, dead_code)]

    #[derive(Clone, Copy)]
    pub struct Marker;

    pub trait Tok {
        fn peek(c: &str) -> bool;
        fn display() -> &'static str;
    }

    pub trait Peek {
        type Token: Tok;
    }

    pub struct Comma {
        pub at: usize,
    }

    pub fn Comma(_m: Marker) -> Comma {
        Comma { at: 0 }
    }

    impl Tok for Comma {
        fn peek(c: &str) -> bool {
            c.starts_with(',')
        }
        fn display() -> &'static str {
            "`,`"
        }
    }

    pub struct Ident(String);

    impl Tok for Ident {
        fn peek(c: &str) -> bool {
            c.chars().next().map_or(false, |ch| ch.is_alphabetic())
        }
        fn display() -> &'static str {
            "identifier"
        }
    }

    impl Peek for Ident {
        type Token = Self;
    }

    impl<F: Copy + FnOnce(Marker) -> T, T: Tok> Peek for F {
        type Token = T;
    }

    fn peek_impl(c: &str, p: fn(&str) -> bool, d: fn() -> &'static str) -> String {
        format!("{} {}", p(c), d())
    }

    fn peek<T: Peek>(c: &str, token: T) -> bool {
        let _ = token;
        T::Token::peek(c)
    }

    fn lookahead<T: Peek>(c: &str, token: T) -> String {
        let _ = token;
        peek_impl(c, T::Token::peek, T::Token::display)
    }

    #[allow(dead_code)]
    fn ident_marker(_m: Marker) -> Ident {
        Ident(String::new())
    }

    pub fn run() {
        println!("{} {}", peek(",x", Comma), peek("x,", Comma));
        println!("{}", lookahead(",", Comma));
        println!("{} {}", peek("ab", ident_marker), lookahead("1", ident_marker));
        let _ = Comma(Marker).at;
        let _ = Ident(String::from("q")).0;
    }
}

mod user_box {
    #![allow(non_snake_case, dead_code)]

    #[derive(Clone, Copy)]
    pub struct Marker;

    pub trait Tok {
        fn peek(c: &str) -> bool;
        fn display() -> &'static str;
    }

    pub trait Peek {
        type Token: Tok;
    }

    pub struct Box {
        pub at: usize,
    }

    pub fn Box(_m: Marker) -> Box {
        Box { at: 0 }
    }

    impl Tok for Box {
        fn peek(c: &str) -> bool {
            c.starts_with(',')
        }
        fn display() -> &'static str {
            "`,`"
        }
    }

    pub struct Ident(String);

    impl Tok for Ident {
        fn peek(c: &str) -> bool {
            c.chars().next().map_or(false, |ch| ch.is_alphabetic())
        }
        fn display() -> &'static str {
            "identifier"
        }
    }

    impl Peek for Ident {
        type Token = Self;
    }

    impl<F: Copy + FnOnce(Marker) -> T, T: Tok> Peek for F {
        type Token = T;
    }

    fn peek_impl(c: &str, p: fn(&str) -> bool, d: fn() -> &'static str) -> String {
        format!("{} {}", p(c), d())
    }

    fn peek<T: Peek>(c: &str, token: T) -> bool {
        let _ = token;
        T::Token::peek(c)
    }

    fn lookahead<T: Peek>(c: &str, token: T) -> String {
        let _ = token;
        peek_impl(c, T::Token::peek, T::Token::display)
    }

    #[allow(dead_code)]
    fn ident_marker(_m: Marker) -> Ident {
        Ident(String::new())
    }

    pub fn run() {
        println!("{} {}", peek(",x", Box), peek("x,", Box));
        println!("{}", lookahead(",", Box));
        println!("{} {}", peek("ab", ident_marker), lookahead("1", ident_marker));
        let _ = Box(Marker).at;
        let _ = Ident(String::from("q")).0;
    }
}

fn main() {
    comma::run();
    user_box::run();
}
