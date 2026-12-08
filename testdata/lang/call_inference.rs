// Inference at call sites: Self's generics from `Type::f(..).unwrap()` into
// an annotated binding, the trait impl chosen by argument when several
// declare the same fn (`From<&[A]>` vs `From<Owned>`), impl-only params
// bound through arguments, closures passed as `impl FnOnce(..) -> R` to
// methods (R unbound), get_unchecked with a field index, and try_fold.
use std::marker::PhantomData;

#[derive(Debug)]
struct ZV<'a, T> {
    bytes: &'a [u8],
    _m: PhantomData<T>,
}

#[derive(Debug)]
struct PErr;

impl<'a, T: Default + std::fmt::Debug> ZV<'a, T> {
    fn parse(bytes: &'a [u8]) -> Result<Self, PErr> {
        if bytes.len() % 2 == 0 { Ok(ZV { bytes, _m: PhantomData }) } else { Err(PErr) }
    }
    fn first(bytes: &'a [u8]) -> Option<Self> {
        if bytes.is_empty() { None } else { Some(ZV { bytes, _m: PhantomData }) }
    }
    fn show(&self) -> String {
        format!("{} {:?}", self.bytes.len(), T::default())
    }
}

struct Owned<T>(Vec<T>);

#[derive(Debug)]
struct Bag<T> {
    items: Vec<T>,
    from: &'static str,
}

impl<T> From<Owned<T>> for Bag<T> {
    fn from(o: Owned<T>) -> Self {
        Bag { items: o.0, from: "owned" }
    }
}

impl<A: Clone + Into<T>, T> From<&[A]> for Bag<T> {
    fn from(s: &[A]) -> Self {
        Bag { items: s.iter().cloned().map(Into::into).collect(), from: "slice" }
    }
}

trait Enc {
    fn as_slices<R>(&self, cb: impl FnOnce(&[&[u8]]) -> R) -> R;
    fn enc_len(&self) -> usize {
        self.as_slices(|slices| slices.iter().map(|s| s.len()).sum())
    }
    fn first_byte(&self) -> Option<u8> {
        self.as_slices(|s| s.first().and_then(|b| b.first().copied()))
    }
}

impl Enc for str {
    fn as_slices<R>(&self, cb: impl FnOnce(&[&[u8]]) -> R) -> R {
        cb(&[self.as_bytes()])
    }
}

impl Enc for String {
    fn as_slices<R>(&self, cb: impl FnOnce(&[&[u8]]) -> R) -> R {
        cb(&[self.as_bytes(), b"!"])
    }
}

struct Cursor<'a> {
    data: &'a [u16],
    index: usize,
}

impl<'a> Iterator for Cursor<'a> {
    type Item = u16;
    fn next(&mut self) -> Option<u16> {
        if self.index >= self.data.len() {
            return None;
        }
        let v = unsafe { *self.data.get_unchecked(self.index) };
        self.index += 1;
        Some(v)
    }
}

fn total(xs: &[u32]) -> Option<u32> {
    let data: u32 = xs
        .iter()
        .map(|v| u32::try_from(*v as u64 * 2).ok())
        .try_fold(0u32, |s, v| s.checked_add(v?))?;
    Some(data)
}

fn main() {
    let a: ZV<u16> = ZV::parse(&[1, 2]).unwrap();
    let b: ZV<char> = ZV::first(&[1]).expect("x");
    println!("{} | {}", a.show(), b.show());

    let s: Bag<u64> = Bag::from(&[1u8, 2, 3][..]);
    let o: Bag<u64> = Bag::from(Owned(vec![9u64]));
    println!("{:?} {:?}", s, o);

    println!("{} {}", "hello".enc_len(), String::from("ab").enc_len());
    println!("{:?} {:?}", "".first_byte(), String::from("xy").first_byte());

    let c = Cursor { data: &[7, 8, 9], index: 1 };
    println!("{:?}", c.collect::<Vec<_>>());

    let v = vec![1u8, 2, 3, 250];
    let x: Option<u8> = v.iter().try_fold(0u8, |acc, &x| acc.checked_add(x));
    let y: Option<u16> = v.iter().try_fold(0u16, |acc, &x| acc.checked_add(x as u16));
    let r: Result<i32, String> = [1, 2, 3].iter().try_fold(10, |acc, &x| {
        if x == 2 { Err(format!("bad {}", x)) } else { Ok(acc + x) }
    });
    let q: Result<i32, String> = [1, 2, 3].iter().try_fold(10, |acc, &x| Ok(acc * x));
    let e: Vec<i64> = Vec::new();
    let f = e.iter().try_fold(7i64, |acc, x| acc.checked_mul(*x));
    let g = [2i64, 3].iter().try_fold(1i64, |acc, x| acc.checked_mul(*x));
    println!("{:?} {:?} {:?} {:?} {:?} {:?}", x, y, r, q, f, g);
    println!("{:?} {:?}", total(&[1, 2, 3]), total(&[u32::MAX, 1]));
}
