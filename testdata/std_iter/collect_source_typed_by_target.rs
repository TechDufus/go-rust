// The collect target's FromIterator item type fixes an owned source's
// generic parameters (synstructure: `Some(Pair::End(b)).into_iter().collect()`
// into a Punctuated<T, Plus>), and an evaluated source is not evaluated twice.
fn side(n: u32) -> Option<u32> {
    println!("side {}", n);
    Some(n)
}

// A generic enum variant whose second param is fixed only by the collect
// target (synstructure: `Some(Pair::End(b)).into_iter().collect()` into a
// `Punctuated<T, Token![+]>` field).
#[derive(Debug, Clone, Default)]
struct Plus;

#[derive(Debug)]
enum Pair<T, P> {
    Punctuated(T, P),
    End(T),
}

#[derive(Debug, Default)]
struct Punctuated<T, P> {
    inner: Vec<(T, P)>,
    last: Option<Box<T>>,
}

impl<T, P> FromIterator<Pair<T, P>> for Punctuated<T, P> {
    fn from_iter<I: IntoIterator<Item = Pair<T, P>>>(i: I) -> Self {
        let mut p = Punctuated { inner: Vec::new(), last: None };
        for pair in i {
            match pair {
                Pair::Punctuated(a, b) => p.inner.push((a, b)),
                Pair::End(a) => p.last = Some(Box::new(a)),
            }
        }
        p
    }
}

impl<T, P: Default> FromIterator<T> for Punctuated<T, P> {
    fn from_iter<I: IntoIterator<Item = T>>(i: I) -> Self {
        let mut p = Punctuated { inner: Vec::new(), last: None };
        for t in i {
            p.inner.push((t, P::default()));
        }
        p
    }
}

#[derive(Debug)]
struct Pred {
    name: String,
    bounds: Punctuated<u32, Plus>,
}

fn main() {
    let v: Vec<u32> = side(3).into_iter().collect();
    println!("{:?}", v);
    let pred = Pred {
        name: "T".to_string(),
        bounds: Some(Pair::End(7u32)).into_iter().collect(),
    };
    println!("{:?}", pred);
    let b: Punctuated<u32, Plus> = vec![Pair::Punctuated(1, Plus), Pair::End(2)].into_iter().collect();
    println!("{:?}", b);
    let c: Punctuated<u32, Plus> = [4u32, 5].into_iter().collect();
    println!("{:?}", c);
}
