// Slice-newtype DSTs with zero-sized marker fields (zerovec's VarZeroSlice),
// `.into()` through `From<&Newtype<T>>` with T taken from the target,
// `&[] as *const [u8]` typing the empty literal, `&[T]`.into() a Vec, trait
// functions whose Self shows only in a `&[Self]` argument, flat_map over
// arrays returned by value, and `self as *const Self` in `impl .. for str`.
use std::marker::PhantomData;

#[repr(transparent)]
struct VS<T: ?Sized> {
    _m: PhantomData<T>,
    data: [u8],
}

impl<T: ?Sized> VS<T> {
    fn from_bytes(b: &[u8]) -> &Self {
        unsafe { &*(b as *const [u8] as *const Self) }
    }
    fn new_empty() -> &'static Self {
        unsafe { &*(&[] as *const [u8] as *const Self) }
    }
    fn len(&self) -> usize {
        self.data.len()
    }
    fn bytes(&self) -> &[u8] {
        &self.data
    }
}

enum VZ<'a, T: ?Sized> {
    Borrowed(&'a VS<T>),
    Owned(Vec<u8>),
}

impl<'a, T: ?Sized> From<&'a VS<T>> for VZ<'a, T> {
    fn from(s: &'a VS<T>) -> Self {
        VZ::Borrowed(s)
    }
}

impl<'a, T: ?Sized> VZ<'a, T> {
    fn len(&self) -> usize {
        match self {
            VZ::Borrowed(s) => s.len(),
            VZ::Owned(v) => v.len() + 100,
        }
    }
    fn to_owned(&self) -> VZ<'static, T> {
        match self {
            VZ::Borrowed(s) => VZ::Owned(s.bytes().into()),
            VZ::Owned(v) => VZ::Owned(v.clone()),
        }
    }
}

fn make(empty: bool) -> VZ<'static, str> {
    if empty {
        VS::new_empty().into()
    } else {
        VZ::Owned(vec![1, 2, 3])
    }
}

#[derive(Clone, Copy, Debug)]
#[repr(transparent)]
struct Raw2([u8; 2]);

trait Ule: Sized + Copy {
    fn slice_as_bytes(s: &[Self]) -> Vec<u8>;
    fn one(x: Self) -> u8;
}

impl Ule for Raw2 {
    fn slice_as_bytes(s: &[Self]) -> Vec<u8> {
        s.iter().flat_map(|r| r.0).collect()
    }
    fn one(x: Self) -> u8 {
        x.0[0] + x.0[1]
    }
}

impl Ule for u8 {
    fn slice_as_bytes(s: &[Self]) -> Vec<u8> {
        s.to_vec()
    }
    fn one(x: Self) -> u8 {
        x
    }
}

trait AsBytes {
    fn raw_len(&self) -> usize;
}

impl AsBytes for str {
    fn raw_len(&self) -> usize {
        let bytes = unsafe { std::slice::from_raw_parts(self as *const Self as *const u8, std::mem::size_of_val(self)) };
        bytes.len()
    }
}

fn main() {
    let b: VZ<str> = VS::from_bytes(&[1, 2]).into();
    println!("{} {} {} {}", make(true).len(), make(false).len(), b.len(), b.to_owned().len());

    let n = Raw2([3, 4]);
    let mut out = [0u8; 4];
    out[0..2].copy_from_slice(&Ule::slice_as_bytes(&[n]));
    println!("{:?} {:?}", out, Ule::slice_as_bytes(&[7u8, 8]));
    println!("{} {}", Ule::one(n), Ule::one(9u8));
    println!("{}", "héllo".raw_len());
}
