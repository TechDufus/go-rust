macro_rules! square {
    ($x:expr) => {
        $x * $x
    };
}

macro_rules! maxm {
    ($x:expr) => { $x };
    ($x:expr, $($rest:expr),+) => {{
        let a = $x;
        let b = maxm!($($rest),+);
        if a > b { a } else { b }
    }};
}

macro_rules! make_struct {
    ($name:ident { $($field:ident : $ty:ty),* }) => {
        #[derive(Debug)]
        struct $name {
            $($field: $ty),*
        }
    };
}

macro_rules! hashmap {
    ($($k:expr => $v:expr),* $(,)?) => {{
        let mut m = std::collections::BTreeMap::new();
        $(m.insert($k, $v);)*
        m
    }};
}

make_struct!(Person { name: String, age: u32 });

macro_rules! count {
    () => { 0usize };
    ($head:tt $($tail:tt)*) => { 1usize + count!($($tail)*) };
}

fn main() {
    println!("{}", square!(2 + 3));
    println!("{}", maxm!(3, 9, 4, 1));
    let p = Person { name: "Al".to_string(), age: 30 };
    println!("{:?}", p);
    let m = hashmap! { "a" => 1, "b" => 2, };
    println!("{:?}", m);
    println!("{}", count!(a b c d));
    let x = 5;
    macro_rules! show {
        ($e:expr) => {
            println!("{} = {}", stringify!($e), $e);
        };
    }
    show!(x + 1);
    show!(square!(x));
    assert_eq!(square!(3), 9);
    assert!(x > 1, "x should be big");
    let v: Vec<u8> = vec![];
    println!("{} {}", v.is_empty(), concat!("a", 1, "b"));
}
