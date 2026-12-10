// Structs with an unsized tail (`Fat<[T]>`): literals and tuple constructors
// size the tail from their initializer (`[1, 2, 3]`, `[0; 2]`, nested), and
// `&Fat<[T; N]>` / `&mut` / `Box` unsize to `Fat<[T]>` viewing the array.
struct Fat<T: ?Sized> {
    tag: &'static str,
    ptr: T,
}
struct Node<T: ?Sized>(u8, T);

fn sum(x: &Fat<[isize]>) -> isize {
    x.ptr.iter().sum()
}
fn bump(x: &mut Fat<[i64]>) {
    for v in x.ptr.iter_mut() {
        *v += 1;
    }
}
fn deep(x: &Fat<Fat<[u8]>>) -> (usize, &'static str, &'static str) {
    (x.ptr.ptr.len(), x.tag, x.ptr.tag)
}
fn node_len(n: &Node<[u16]>) -> (u8, usize) {
    (n.0, n.1.len())
}

fn main() {
    let f = Fat { tag: "a", ptr: [1, 2, 3] };
    println!("{} {}", sum(&f), f.ptr[2]);
    let mut g = Fat { tag: "b", ptr: [10, 20] };
    bump(&mut g);
    println!("{:?} {}", g.ptr, g.tag);
    let z = Fat { tag: "z", ptr: [7i64; 4] };
    let r: &Fat<[i64]> = &z;
    println!("{} {}", r.ptr.len(), r.tag);
    let d = Fat { tag: "outer", ptr: Fat { tag: "inner", ptr: [1u8, 2] } };
    println!("{:?}", deep(&d));
    let n = Node(9, [1, 2, 3, 4]);
    println!("{:?}", node_len(&n));
    let b: Box<Node<[u16]>> = Box::new(Node(3, []));
    println!("{:?}", node_len(&b));
}
