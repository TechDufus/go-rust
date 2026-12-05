// A const generic parameter left open by a call is fixed by a later use of
// the value: a comparison, or a slice pattern.
struct Foo<const N: usize, T = [u8; N]>(T);

impl<const N: usize> Foo<N> {
    fn new() -> Self {
        Foo([0; N])
    }
}

struct A<const N: usize> {
    arr: [u8; N],
}

impl<const N: usize> A<N> {
    fn new() -> Self {
        A { arr: [7; N] }
    }
    fn value(&self) -> usize {
        N
    }
}

fn main() {
    println!("{}", Foo::new().0 == [0; 4]);
    let a = A::new();
    let [x, y, z] = a.arr;
    println!("{} {} {} {}", x, y, z, a.value());
    println!("{:?}", a.arr);
}
