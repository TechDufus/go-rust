// DefaultHasher is SipHash-1-3 keyed (0, 0) over the bytes std's Hash
// impls write: integers / bool / char natively, str + 0xff, sequences
// with a usize length prefix, derived enums (Option / Result too) with
// their isize or repr discriminant first; user impls and RandomState.
mod builtin {
    use std::collections::hash_map::DefaultHasher;
    use std::hash::{Hash, Hasher};

    #[derive(Hash)]
    struct P {
        a: u32,
        b: String,
        c: (i8, bool),
    }

    #[derive(Hash)]
    enum E {
        A,
        B(u16),
    }

    fn h<T: Hash + ?Sized>(x: &T) -> u64 {
        let mut s = DefaultHasher::new();
        x.hash(&mut s);
        s.finish()
    }

    pub fn run() {
        println!("{}", h(&42u32));
        println!("{}", h("hello"));
        println!("{}", h(&[1u8, 2, 3][..]));
        println!("{}", h(&vec![1i64, -2]));
        println!("{}", h(&P { a: 7, b: "x".into(), c: (-1, true) }));
        println!("{} {}", h(&E::A), h(&E::B(9)));
        println!("{} {}", h(&'z'), h(&(1u8, 2u64)));
        let mut s = DefaultHasher::new();
        s.write_u8(1);
        s.write(&[2, 3, 4, 5, 6, 7, 8, 9, 10]);
        s.write_usize(11);
        println!("{}", s.finish());
    }
}

mod user_and_enums {
    use std::collections::hash_map::{DefaultHasher, RandomState};
    use std::hash::{BuildHasher, Hash, Hasher};

    struct Caseless(String);
    impl Hash for Caseless {
        fn hash<H: Hasher>(&self, state: &mut H) {
            for b in self.0.bytes() {
                state.write_u8(b.to_ascii_lowercase());
            }
            state.write_usize(self.0.len());
        }
    }

    #[derive(Hash)]
    #[repr(u8)]
    enum Small {
        X = 3,
        Y(u8) = 7,
    }

    #[derive(Hash)]
    struct Wrap<T> {
        inner: Option<T>,
        r: Result<u8, String>,
    }

    fn h<T: Hash + ?Sized>(x: &T) -> u64 {
        let mut s = DefaultHasher::default();
        Hash::hash(x, &mut s);
        s.finish()
    }

    pub fn run() {
        println!("{} {}", h(&Caseless("AbC".into())), h(&Caseless("abc".into())));
        println!("{} {}", h(&Small::X), h(&Small::Y(1)));
        println!("{}", h(&Wrap { inner: Some(vec!["a".to_string(), "bc".into()]), r: Ok(2) }));
        println!("{}", h(&Wrap::<i32> { inner: None, r: Err("e".into()) }));
        println!("{} {}", h(&-5i128), h(&[[1u16, 2], [3, 4]]));
        let rs = RandomState::new();
        let a = rs.hash_one("key");
        let mut b = rs.build_hasher();
        "key".hash(&mut b);
        println!("{}", a == b.finish());
        let mut c = DefaultHasher::new();
        c.write_i64(-1);
        c.write(b"z");
        println!("{}", c.finish());
    }
}

fn main() {
    builtin::run();
    user_and_enums::run();
}
