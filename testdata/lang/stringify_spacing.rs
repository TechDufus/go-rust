macro_rules! s { ($($t:tt)*) => { stringify!($($t)*) } }
macro_rules! f26444 {
    ($($beginning:ident),*; $middle:ident; $($end:ident),*) => {
        stringify!($($beginning,)* $middle $(,$end)*)
    }
}
macro_rules! e { ($e:expr) => { stringify!($e) } }
macro_rules! ty { ($t:ty) => { stringify!($t) } }
fn main() {
    println!("{}", stringify!(a, b; c));
    println!("{}", stringify!(foo(1, 2) + bar[3]));
    println!("{}", stringify!(x.y.0 = -1;));
    println!("{}", stringify!(Vec<i32>::new()));
    println!("{}", stringify!(#[derive(Debug)] struct S { a: u8 }));
    println!("{}", stringify!(&mut x as *const u8));
    println!("{}", stringify!(a::b::<c>(d)));
    println!("{}", stringify!(|x| x + 1));
    println!("{}", stringify!(if a { b } else { c }));
    println!("{}", s!(a , b ; c));
    println!("{}", s!(foo ( 1 ) . bar));
    println!("{}", f26444!(a, b; c; d, e));
    println!("{}", f26444!(; f ;));
    println!("{}", e!(1 + 2 * foo(x,y)));
    println!("{}", ty!(Vec<Option<i32>>));
    println!("{}", stringify!('a' "s" 1.0 b'x' r"raw"));
    println!("{}", stringify!(x!= y && !z));
    println!("{}", stringify!(a=>b, c:: d));
}
