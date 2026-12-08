// Slice-newtype DSTs over associated types (zerovec's ZeroSlice<T>([T::ULE])),
// const generic args from `$n:expr` fragments and `{ size_of::<T>() }`,
// const params of tuple-struct constructors inferred from their arguments,
// and try_for_each typed by its closure's Result.
use core::mem::size_of;
#[derive(Clone, Copy, Debug, PartialEq)]
#[repr(transparent)]
pub struct RawBytesULE<const N: usize>(pub [u8; N]);

pub trait AsULE: Copy {
    type ULE: Copy;
    fn to_unaligned(self) -> Self::ULE;
    fn from_unaligned(u: Self::ULE) -> Self;
}

macro_rules! impl_ule {
    ($t:ty) => {
        impl AsULE for $t {
            type ULE = RawBytesULE<{ size_of::<$t>() }>;
            fn to_unaligned(self) -> Self::ULE {
                RawBytesULE(self.to_le_bytes())
            }
            fn from_unaligned(u: Self::ULE) -> Self {
                <$t>::from_le_bytes(u.0)
            }
        }
    };
}
impl_ule!(u16);
impl_ule!(u32);

#[repr(transparent)]
pub struct ZeroSlice<T: AsULE>([T::ULE]);

impl<T: AsULE> ZeroSlice<T> {
    pub fn from_ule_slice(slice: &[T::ULE]) -> &Self {
        unsafe { &*(slice as *const [T::ULE] as *const Self) }
    }
    pub fn as_ule_slice(&self) -> &[T::ULE] {
        &self.0
    }
    pub fn len(&self) -> usize {
        self.0.len()
    }
    pub fn get(&self, i: usize) -> Option<T> {
        self.as_ule_slice().get(i).copied().map(T::from_unaligned)
    }
    pub fn get_subslice(&self, r: core::ops::Range<usize>) -> Option<&ZeroSlice<T>> {
        self.0.get(r).map(ZeroSlice::from_ule_slice)
    }
}

fn zero_slice() {
    let data = [1u16.to_unaligned(), 513u16.to_unaligned(), 7u16.to_unaligned()];
    let z: &ZeroSlice<u16> = ZeroSlice::from_ule_slice(&data);
    println!("{} {:?} {:?}", z.len(), z.get(1), z.get(5));
    let s = z.get_subslice(1..3).unwrap();
    println!("{} {:?}", s.len(), s.get(0));
    let w = [9u32.to_unaligned()];
    println!("{:?}", ZeroSlice::<u32>::from_ule_slice(&w).get(0));
}

#[derive(Clone, Copy, Debug)]
pub struct R<const N: usize>(pub [u8; N]);


fn four() -> R<4> {
    R(7u32.to_le_bytes())
}

fn const_ctor() {
    let a = R([1, 2, 3]);
    println!("{:?} {:?}", four(), a);
}

fn check(buf: &mut Vec<char>, start: usize, label: &[char]) -> bool {
    let normalized = &mut buf[start..];
    if let Err(()) = normalized
        .iter_mut()
        .zip(label.iter())
        .try_for_each(|(n, d)| {
            if *n == *d {
                Ok(())
            } else {
                *n = '\u{FFFD}';
                Err(())
            }
        })
    {
        return true;
    }
    false
}

fn try_each() {
    let mut b = vec!['a', 'b', 'c', 'd'];
    println!("{}", check(&mut b, 1, &['b', 'c']));
    println!("{}", check(&mut b, 1, &['b', 'x']));
    println!("{:?}", b);
    let r: Result<(), String> = [1, 2, 3].iter().try_for_each(|x| if *x < 3 { Ok(()) } else { Err(format!("big {}", x)) });
    println!("{:?}", r);
}

struct Q<const N: usize>([u8; N]);
macro_rules! mk {
    ($n:expr) => {
        Q::<$n>([0; $n])
    };
}
macro_rules! ty {
    ($n:expr) => {
        type R2 = Q<$n>;
    };
}
ty!(2);
fn frag_const() {
    let r = mk!(3);
    let q: R2 = Q([1, 2]);
    println!("{} {}", r.0.len(), q.0.len());
}

fn main() {
    zero_slice();
    const_ctor();
    try_each();
    frag_const();
}
