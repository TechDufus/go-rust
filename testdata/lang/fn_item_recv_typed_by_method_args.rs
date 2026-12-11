// A generic fn item used as a method receiver with `_` in its turbofish
// (`multispace1::<_, ContextError>.parse_next(&mut input)`, winnow): the
// method's arguments, what the fn is called with, bind the open generics.
trait Parser<I, O, E> {
    fn parse_next(&mut self, input: &mut I) -> Result<O, E>;
}
impl<I, O, E, F: FnMut(&mut I) -> Result<O, E>> Parser<I, O, E> for F {
    fn parse_next(&mut self, input: &mut I) -> Result<O, E> {
        self(input)
    }
}

fn first<I: AsRef<str>, E>(input: &mut I) -> Result<usize, E> {
    Ok(input.as_ref().len())
}

fn main() {
    let mut s = "abc";
    println!("{:?}", first::<_, ()>.parse_next(&mut s));
    let mut t = String::from("xy");
    println!("{:?}", first::<_, u8>.parse_next(&mut t));
}
