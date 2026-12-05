//~ E0119
trait Show {}
trait Pick<T> {}
trait Gen {}

struct A;
struct W<T>(T);
struct Err<T>(T);

impl Show for A {}
impl Show for A {} // E0119: same type twice

impl Pick<u8> for A {}
impl Pick<i64> for A {} // fine: different trait arguments

impl<T> Gen for W<T> {}
impl Gen for W<u8> {} // E0119: W<u8> is covered by W<T>

impl<T> Show for W<T> {}
impl<T> Show for Err<T> {} // fine: different self types

// fine: U is implicitly Sized, so &U and &[U] never coincide
impl<U> Pick<&U> for W<()> {}
impl<U> Pick<&[U]> for W<()> {}

impl<T> From<Err<T>> for Err<T> { // E0119: core's impl<T> From<T> for T
    fn from(e: Err<T>) -> Self {
        e
    }
}

fn main() {}
