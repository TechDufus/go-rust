// A private inherent method or field is no candidate outside its module:
// method calls and field reads there autoderef to the Deref target's.
#[derive(Default)]
pub struct Bar2 {
    i: i32,
}
impl Bar2 {
    fn f(&self) -> &'static str {
        "Bar2::f"
    }
}

mod foo {
    pub struct Bar {
        i: crate::Bar2,
    }
    impl Bar {
        pub fn new(n: i32) -> Bar {
            Bar { i: crate::Bar2 { i: n } }
        }
        fn f(&self) -> &'static str {
            "Bar::f"
        }
        pub fn g(&self) -> &'static str {
            "Bar::g"
        }
    }
    impl std::ops::Deref for Bar {
        type Target = crate::Bar2;
        fn deref(&self) -> &crate::Bar2 {
            &self.i
        }
    }
    pub fn inside(bar: &Bar) -> (&'static str, i32) {
        (bar.f(), bar.i.i)
    }
}

fn main() {
    let bar = foo::Bar::new(7);
    println!("{:?}", foo::inside(&bar));
    println!("{} {} {}", bar.f(), bar.g(), bar.i);
}
