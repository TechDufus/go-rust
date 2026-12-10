// A provided method of a generic trait sees the trait parameters the impl
// names (`impl A<u8> for String`: T = u8), one instance per impl; an
// unsuffixed literal for T takes the type another parameter's bound fixes.
trait A<T> {
    fn g(&self, x: T) -> T {
        x
    }
    fn name(&self, _x: &T) -> &'static str {
        std::any::type_name::<T>()
    }
}
impl A<isize> for isize {}
impl A<u8> for String {}
impl A<String> for u8 {}

fn f<T, V: A<T>>(i: V, j: T) -> T {
    i.g(j)
}

fn main() {
    println!("{}", f(0isize, 2));
    assert_eq!(single::f(0, 2), 2);
    println!("{}", f(String::new(), 7));
    println!("{}", f(1u8, "s".to_string()));
    println!("{}", 5u8.g("t".to_string()));
    println!("{} {}", 3isize.name(&1), 4u8.name(&String::new()));
}

mod single {
    pub trait B<T> {
        fn h(&self, x: T) -> T {
            x
        }
    }
    impl B<isize> for isize {}
    pub fn f<T, V: B<T>>(i: V, j: T) -> T {
        i.h(j)
    }
}
