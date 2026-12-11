// `zip(b)` / `zip(&w)` where b: &W and a user `impl IntoIterator for &W`
// returning a std iterator (strsim generic_jaro over StringWrapper).
use std::str::Chars;

struct StringWrapper<'a>(&'a str);

impl<'a, 'b> IntoIterator for &'a StringWrapper<'b> {
    type Item = char;
    type IntoIter = Chars<'b>;
    fn into_iter(self) -> Self::IntoIter {
        self.0.chars()
    }
}

fn pairs<'a, 'b, I1, I2, E1, E2>(a: &'a I1, b: &'b I2) -> usize
where
    &'a I1: IntoIterator<Item = E1>,
    &'b I2: IntoIterator<Item = E2>,
    E1: PartialEq<E2>,
{
    let flags = vec![true, false, true, true];
    let mut same = 0;
    let mut b_iter = flags.iter().zip(b);
    for (f, ch1) in flags.iter().zip(a) {
        if let Some((g, ch2)) = b_iter.next() {
            if *f && *g && ch1 == ch2 {
                same += 1;
            }
        }
    }
    same
}

fn main() {
    let x = StringWrapper("abcd");
    let y = StringWrapper("abxd");
    println!("{} {}", pairs(&x, &y), pairs(&x, &x));
    let v: Vec<(usize, char)> = (0..9).zip(&y).collect();
    println!("{:?}", v);
}
