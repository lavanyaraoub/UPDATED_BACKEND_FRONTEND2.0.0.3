# Rotary table: Panasonic A6 absolute mode 2 → mode 4 (infinite rotation)

## Why

The live drive is the A6 BF model (product `0x613C0017` → `configs/a6minas_bf.yml`,
`drive_x_ratio: 30000` counts/degree), so one table revolution is 10,800,000
counts. The drive position `0x6064` and target `0x607A` are signed 32-bit, so
running in one direction exceeds the range after **~198.8 table revolutions**
("absolute target overflow"). The field log already shows revolution 129
(count 1,393,502,379) in the `B90/B180/B270/B0` loop. In Pr0.15 = 2 the
multi-turn counter also wraps at a motor-revolution count that is not a
multiple of the 1:300 gearbox, so the power-up angle is wrong after an
overflow.

In **Pr0.15 = 4** with **Pr6.88 = 299** (1:300 gearbox) one multi-turn wrap
(300 motor revolutions) is exactly one table revolution: the absolute position is valid at every power-up however
far the table has turned.

## What the software now does (axes with an `absolute_encoder:` block)

| Area | Before | Now (mode 4) |
|---|---|---|
| Position used for maths | raw 32-bit `0x6064` | continuous 64-bit position built every 1 ms from `0x6064` (`rotaryabs.Tracker`); correct whether the drive wraps `0x6064` at one table revolution or at 2³² |
| Program moves (G90/A…), Zero Ref | absolute `0x607A` target | same home-referenced target maths, sent as a **relative** PP move (controlword bit 6) — cannot overflow |
| G91 / step mode | `actual + delta` absolute | the delta itself, relative |
| Home calibration | `homing_apos` | `homing_apos` kept inside the drive's window and tagged with `homing_abs_frame`; a home from Pr0.15 = 2 is **rejected** |
| Startup | — | Pr0.15, Pr6.88 and `0x60F2` read back by SDO; mismatch ⇒ absolute moves and Zero Ref blocked + alarm (jog, multiturn reset, Error-40 recovery still work) |

Axes without the block (Delta, Nidec, Veichi, or an A6 YAML with the block
removed) run exactly the previous code path.

## Drive parameters (PANATERM or front panel)

| Parameter | Value | Note |
|---|---|---|
| Pr0.15 Absolute encoder setup | **4** | infinite rotation absolute |
| Pr6.88 Multi-turn data upper limit | **299** | gearbox ratio − 1 (1:300) |
| `0x60F2` Positioning option code | **2** | relative moves measured from actual position; written by `configure:` at every start |
| Electronic gear | unchanged | one table revolution must remain 360 × `drive_x_ratio` = 10,800,000 command units (36,000 per motor revolution) |

Pr0.15 / Pr6.88 take effect only after **EEPROM write + drive power cycle**,
followed by an **absolute encoder clear** (the app's Multiturn Reset does this).

## Commissioning sequence

1. Set Pr0.15 = 4, Pr6.88 = 299, write EEPROM, power-cycle the drive.
2. Deploy this build (`make all`; the `jamun` binary and `commands/*.so` in the
   archive are the OLD prebuilt ones and must be rebuilt on the Pi).
3. Start the app. Check the log for:
   - `[ABS-MODE4] A: Pr0.15 absolute encoder setup (0x3015) = 4 (expected 4)`
   - `... Pr6.88 ... = 299`, `... 0x60F2 ... = 2`
   - alarm *"drive is in absolute mode 4 — perform Multiturn Reset and apply
     Home Offset once"* — expected, the old home is from Pr0.15 = 2.
4. Run **Multiturn Reset**, then set/apply **Home Offset** as usual.
   `settings.json` gains `"homing_abs_frame": "pr0.15=4;pr6.88=299;modulo=10800000"`.
   (The current `settings.json` home is also stale for another reason:
   `homing_drive_x_ratio` is 120000 but the live drive uses 30000.)
5. Zero Ref, then index tests (below).

If the SDO read of `0x3015`/`0x3688` fails on your firmware (object index not
as assumed), confirm the values on the drive manually and set
`verify_parameters: false` in `configs/a6minas_bf.yml`.

If `drive_x_ratio` is ever changed in the YAML, `modulo_counts` must be changed
with it (= 360 × `drive_x_ratio`, with Pr6.88 = gearbox ratio − 1 = 299); startup refuses mode 4 if
they disagree.

## Bench tests before production

1. **Relative semantics:** jog away ~20°, then command `A90`. Must land on 90°
   (proves `0x60F2 = 2` makes relative moves start from the actual position,
   not the last PP target).
2. **Seam:** index across 0° both ways (`A350` → `A10` → `A350`); display and
   landing correct.
3. **Long run:** the `gm_codes/90` loop (`B90/B180/B270/B0`) for **> 200 table
   revolutions** (past the old failure point, ~199). Look for
   `[ABS-MODE4] A: position seam crossed raw=… jump=…` once per revolution:
   `jump ≈ −10,800,000` means the drive wraps at one revolution (expected);
   a jump near ±4,294,967,296 means it wraps at 2³² (also handled).
4. **Power cycle** the drive (and the controller) mid-angle; the angle shown
   after restart must match the physical position.
5. **Reverse with backlash** after the long run; check CCW landing.
6. **Emergency stop during a move**, reset, then a normal move.
7. **Jog stop near 0°:** jog and release close to 0°; jog must release as soon
   as the table stops (not after the 5 s `waitForJogStandstill` limit).

## Rolling back

Remove the `absolute_encoder:` block from the drive YAML and set Pr0.15 back
to 2 (+ power cycle). The home saved in mode 4 will then be rejected; redo
Multiturn Reset + Home Offset.

## Files

- `rotaryabs/` (new): pure-Go maths + tests (`go test ./rotaryabs`).
- `motordriver/abs_mode4.go` (new): YAML validation, SDO verification, alarms.
- `motordriver/abs_mode4_test.go`, `settings/homing_frame_test.go` (new, `-tags=unit`).
- Changed: `pdo_cyclic_task.go`, `ether_cat_gateway.go`, `drive_angle_manipulation.go`,
  `drive_rotation.go` (incl. `waitForJogStandstill` using the continuous position), `move_to_degree.go`, `zero_reference.go`,
  `driver_action_listener.go`, `poll_drive_position.go`, `cmm_position.go`,
  `init_master.go`, `auto_discovery.go`, `ethercatdevicedatatypes/device_config.go`,
  `settings/driver_settings.go`, `configs/a6minas.yml`, `configs/a6minas_bf.yml`.
