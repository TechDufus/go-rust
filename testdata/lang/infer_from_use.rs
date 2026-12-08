// Types rustc infers from later uses: a generic method's type parameter
// pinned by how its result is matched and returned (`match tri!(x.next())
// { Some(t) => t, None => return .. }`), and derived Default of enums.
#[derive(Debug, Default, Clone, Copy)]
enum Pick {
    A,
    #[default]
    B,
}
#[derive(Debug, Default)]
struct W {
    f: Pick,
    n: u8,
    s: String,
}
fn make<T: Default>() -> T {
    T::default()
}
fn defaults() {
    let f: Pick = make();
    let o: Option<Pick> = Some(Default::default());
    println!("{:?} {:?} {:?} {:?}", Pick::default(), f, o, W::default());
    let _ = Pick::A;
}

#[derive(Debug, Default)]
enum Field {
    #[default]
    A,
    B,
}

trait Access {
    fn next_element<T: Default + std::fmt::Debug>(&mut self) -> Result<Option<T>, String>;
}
struct S(u8);
impl Access for S {
    fn next_element<T: Default + std::fmt::Debug>(&mut self) -> Result<Option<T>, String> {
        self.0 += 1;
        if self.0 > 2 { Ok(None) } else { Ok(Some(T::default())) }
    }
}

macro_rules! tri {
    ($e:expr) => {
        match $e {
            Ok(v) => v,
            Err(e) => return Err(e),
        }
    };
}

fn visit<A: Access>(mut seq: A) -> Result<(Field, u8), String> {
    let tag: Field = match tri!(seq.next_element()) {
        Some(tag) => tag,
        None => return Err("missing".to_string()),
    };
    Ok((tag, 7))
}

fn main() {
    defaults();
    println!("{:?} {:?}", visit(S(0)), visit(S(5)));
    let _ = Field::B;
}
