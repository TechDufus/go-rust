// `Tr::m(&x)` takes Self from the argument's type exactly (an `&T` impl for
// a reference argument), and `x.m()` on `x: &Box<T>` probes Box<T>'s impl
// before T's (syn's ToTokens through quote!).
trait ToTokens {
    fn to_tokens(&self, out: &mut Vec<String>);
}

struct Ty(&'static str);

impl ToTokens for Ty {
    fn to_tokens(&self, out: &mut Vec<String>) {
        out.push(self.0.to_string());
    }
}

impl<T: ?Sized + ToTokens> ToTokens for Box<T> {
    fn to_tokens(&self, out: &mut Vec<String>) {
        out.push("box".to_string());
        (**self).to_tokens(out);
    }
}

impl<'a, T: ?Sized + ToTokens> ToTokens for &'a T {
    fn to_tokens(&self, out: &mut Vec<String>) {
        out.push("ref".to_string());
        (**self).to_tokens(out);
    }
}

enum ReturnType {
    Default,
    Type(u8, Box<Ty>),
}

fn render(r: &ReturnType) -> Vec<String> {
    let mut out = Vec::new();
    match r {
        ReturnType::Default => out.push("()".to_string()),
        ReturnType::Type(_, ret_type) => {
            ToTokens::to_tokens(&ret_type, &mut out);
            ToTokens::to_tokens(ret_type, &mut out);
            ret_type.to_tokens(&mut out);
        }
    }
    out
}

fn main() {
    println!("{:?}", render(&ReturnType::Default));
    println!("{:?}", render(&ReturnType::Type(0, Box::new(Ty("u32")))));
    let b = Box::new(Ty("i8"));
    let mut out = Vec::new();
    ToTokens::to_tokens(&b, &mut out);
    ToTokens::to_tokens(&&b, &mut out);
    println!("{:?}", out);
}
