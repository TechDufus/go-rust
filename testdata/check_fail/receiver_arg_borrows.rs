//~ E0499 E0502
struct S {
    a: Vec<u8>,
    b: Vec<u8>,
}
impl S {
    fn foo(&mut self, _x: u8) {}
    fn bar(&mut self) -> u8 {
        1
    }
    fn look(&self, _x: u8) {}
    fn peek(&self) -> u8 {
        1
    }
    fn take(&mut self, _o: &mut S) {}
    fn g(&mut self) {
        self.foo(self.bar());
        self.look(self.bar());
        self.foo(self.peek());
        self.a.push(self.b.len() as u8);
        self.a.push(self.b.pop().unwrap());
    }
}
fn main() {
    let mut v: Vec<u8> = vec![1];
    v.push(v.pop().unwrap());
    v.push(v.len() as u8);
    let mut s = S { a: vec![], b: vec![] };
    s.take(&mut s);
    s.look(s.bar());
    s.a.push(s.b.pop().unwrap());
}
