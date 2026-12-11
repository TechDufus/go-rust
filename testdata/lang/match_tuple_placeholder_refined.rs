// `match (r, g)` over `let mut r = None;` locals whose type is fixed only by
// later arm assignments (`r = Some(b)`, b: u16): the scrutinee tuple takes
// the refined types (anstream WinconCapture::csi_dispatch).
fn rgb(vals: &[u16]) -> Option<(u8, u8, u8)> {
    let mut r = None;
    let mut g = None;
    for &b in vals {
        match (r, g) {
            (None, _) => {
                r = Some(b);
            }
            (Some(_), None) => {
                g = Some(b);
            }
            (Some(r), Some(g)) => {
                return Some((r as u8, g as u8, b as u8));
            }
        }
    }
    None
}

fn main() {
    println!("{:?} {:?}", rgb(&[1, 2, 3]), rgb(&[300, 4]));
}
