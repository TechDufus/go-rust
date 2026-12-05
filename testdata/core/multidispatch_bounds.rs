trait MyTrait<T> { fn get(&self) -> T; }
struct MyType { dummy: usize }
impl MyTrait<usize> for MyType { fn get(&self) -> usize { self.dummy } }
impl MyTrait<u8> for MyType { fn get(&self) -> u8 { self.dummy as u8 } }
fn g<T: std::fmt::Debug, M: MyTrait<T>>(m: M) { println!("{:?}", m.get()); }
fn main() {
    let v = MyType { dummy: 278 };
    g::<u8, _>(MyType { dummy: 278 });
    g::<usize, MyType>(v);
}
