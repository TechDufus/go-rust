// A provided `where Self: Sized` method (no vtable slot) called on a generic
// T = &dyn Trait runs on the trait-object reference, dispatching inside
// (syn Error::new_spanned with quote::ToTokens::into_token_stream).
trait ToTokens {
    fn to_tokens(&self, out: &mut String);
    fn into_token_stream(self) -> String
    where
        Self: Sized,
    {
        let mut s = String::new();
        self.to_tokens(&mut s);
        s
    }
    fn to_token_stream(&self) -> String {
        let mut s = String::new();
        self.to_tokens(&mut s);
        s
    }
}

impl<T: ?Sized + ToTokens> ToTokens for &T {
    fn to_tokens(&self, out: &mut String) {
        (**self).to_tokens(out)
    }
}

struct Ident(&'static str);

impl ToTokens for Ident {
    fn to_tokens(&self, out: &mut String) {
        out.push_str(self.0);
    }
}

fn spanned<T: ToTokens>(tokens: T) -> String {
    tokens.into_token_stream()
}

fn main() {
    let i = Ident("abc");
    let d: &dyn ToTokens = &i;
    println!("{} {} {}", spanned(d), d.to_token_stream(), spanned(&i));
}
