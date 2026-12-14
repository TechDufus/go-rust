// `self.into_tok_stream()` on `&T` (syn's Spanned through quote's
// `impl ToTokens for &T`): the by-value method's Self is `&T`, so the
// referent is neither moved nor dropped (its Rc count stays put).
use std::rc::Rc;

trait ToToks {
    fn to_toks(&self, out: &mut Vec<String>);
    fn to_tok_stream(&self) -> Vec<String> {
        let mut v = Vec::new();
        self.to_toks(&mut v);
        v
    }
    fn into_tok_stream(self) -> Vec<String>
    where
        Self: Sized,
    {
        let mut v = Vec::new();
        self.to_toks(&mut v);
        v
    }
}

impl<'a, T: ?Sized + ToToks> ToToks for &'a T {
    fn to_toks(&self, out: &mut Vec<String>) {
        (**self).to_toks(out);
    }
}

struct Attr {
    tokens: Rc<Vec<String>>,
}

impl ToToks for Attr {
    fn to_toks(&self, out: &mut Vec<String>) {
        out.extend(self.tokens.iter().cloned());
    }
}

trait Spanned {
    fn span(&self) -> usize;
}

impl<T: ?Sized + ToToks> Spanned for T {
    fn span(&self) -> usize {
        self.into_tok_stream().len()
    }
}

fn main() {
    let a = Attr { tokens: Rc::new(vec!["short".into(), "long".into()]) };
    for _ in 0..3 {
        println!("{} strong={}", a.span(), Rc::strong_count(&a.tokens));
    }
}
