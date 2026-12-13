// A written `Flatten<slice::Iter<'_, Vec<T>>>` return type, `to_owned` on a Clone
// type (blanket ToOwned), `impl IntoIterator` params given an iterator, and
// `find_map` on a `dyn Iterator` pulled lazily (the rest stays in it); clap_builder.
use std::iter::Flatten;
use std::slice::Iter;

#[derive(Clone, Debug, PartialEq)]
struct Styled(String);

struct Matched {
    vals: Vec<Vec<u32>>,
}

impl Matched {
    // `Flatten<Iter<'_, Vec<T>>>` as a written return type.
    fn vals_flatten(&self) -> Flatten<Iter<'_, Vec<u32>>> {
        self.vals.iter().flatten()
    }
}

fn names<'a>(xs: &'a [&'static str]) -> impl Iterator<Item = &'static str> + 'a {
    xs.iter().map(|s| *s)
}

// An `impl IntoIterator` parameter given an iterator.
fn first_long<'a>(it: impl IntoIterator<Item = &'a str>) -> Option<usize> {
    it.into_iter().find_map(|s| if s.len() > 2 { Some(s.len()) } else { None })
}

fn main() {
    let m = Matched { vals: vec![vec![1, 2], vec![], vec![3]] };
    let all: Vec<u32> = m.vals_flatten().map(|x| x * 10).collect();
    println!("{:?}", all);

    // `ToOwned` for a Clone type is its clone.
    let s = Styled("x".to_string());
    let o: Styled = s.to_owned();
    println!("{:?} {}", o, o == s);

    // find_map on `impl Iterator` stops at the first hit.
    let src = ["a", "bb", "ccc", "dddd"];
    let hit = names(&src).find_map(|s| if s.len() == 3 { Some(s.to_uppercase()) } else { None });
    println!("{:?}", hit);
    println!("{:?}", first_long(names(&src)));
    println!("{:?}", names(&src[..2]).find_map(|s| s.strip_prefix('z')));
    let mut boxed: Box<dyn Iterator<Item = u32>> = Box::new(vec![3u32, 6, 9, 12, 15].into_iter());
    println!("{:?}", boxed.find_map(|x| if x % 4 == 0 { Some(x / 4) } else { None }));
    println!("{:?}", boxed.next());

    use std::io::Write;
    let mut err: std::io::StderrLock<'static> = std::io::stderr().lock();
    err.write_all(b"").unwrap();
}
