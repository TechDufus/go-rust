// Const generic parameters of an impl taken from the expected type: a
// slice pattern's length, or an annotation, when the self type leaves them
// open (`Foo::<_>`) or defaults them.
struct Foo<const N: usize = 2>;
impl<const N: usize> Foo<N> {
    fn make_arr() -> [u8; N] {
        [7; N]
    }
    fn len() -> usize {
        N
    }
}
struct Grid<const W: usize>([u8; W]);
impl<const W: usize> Grid<W> {
    fn new() -> Self {
        Grid([1; W])
    }
}

fn main() {
    let [a, b, c] = Foo::<_>::make_arr();
    println!("{} {} {}", a, b, c);
    let four: [u8; 4] = Foo::<_>::make_arr();
    println!("{:?}", four);
    println!("{}", Foo::<5>::len());
    let g: Grid<3> = Grid::new();
    println!("{:?}", g.0);
}
