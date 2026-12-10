// Method probe through references: a trait implemented for a reference type
// is found at the autoderef step whose type it names, before the pointee's
// own inherent method of the same name (rustc's probe order).
use std::fmt::Display;

struct Foo;
impl Foo {
    #[allow(dead_code)]
    fn foo(self) -> &'static str {
        "inherent"
    }
    fn tag(&self) -> &'static str {
        "inherent tag"
    }
}
trait Trait {
    fn foo(self) -> &'static str;
}
impl<'a, 'b, 'c> Trait for &'a &'b &'c Foo {
    fn foo(self) -> &'static str {
        "trait on &&&Foo"
    }
}

trait Show {
    fn show(&self) -> String;
}
impl<T: Display> Show for &T {
    fn show(&self) -> String {
        format!("<{}>", **self)
    }
}
trait Tag {
    fn tag(&self) -> &'static str;
}
impl Tag for &Foo {
    fn tag(&self) -> &'static str {
        "trait tag"
    }
}

// writeable's shape: an impl for str and a blanket impl for &T; on a `&str`
// receiver the str impl's `&self` applies first.
trait Len {
    fn len_of(&self) -> usize;
}
impl Len for str {
    fn len_of(&self) -> usize {
        self.len()
    }
}
impl<T: Len + ?Sized> Len for &T {
    fn len_of(&self) -> usize {
        (**self).len_of() + 100
    }
}

fn main() {
    let x = &(&(&Foo));
    println!("{}", x.foo());
    let n = 5;
    let r = &n;
    println!("{}", r.show());
    let f = &Foo;
    println!("{} {}", f.tag(), Foo.tag());
    let s: &str = "abc";
    println!("{}", s.len_of());
}
