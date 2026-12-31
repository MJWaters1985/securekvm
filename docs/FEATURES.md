# Features for daily use

This page lists the features of the web page and the GL-RM4PE's front display,
and where to find them. They were tested on one GL-RM4PE. Nothing here was tested
on a GL-RM1PE or a GL-RMQ1.

The settings named here are in the web page under Settings.

## Layout

- **One bar.** The computers and the most used tools are in one row on top.
  Sound, Screenshot, Virtual media, Wake, Settings and Log out are under More.
- **Save data.** One choice under More sets the lowest video quality, and one
  press on the bar goes back.
- **Lost connection.** The page says when the connection is lost, and comes
  back by itself.
- **Hidden page.** After a minute in a hidden tab the video stops, and it
  starts again when you come back. Sound and a paste go on. You can turn this
  off for each computer (Screen & input).
- **Colours.** Like your device, light or dark. The choice is saved in the
  browser (Screen & input). Full screen is always black.

## Screen and input

- **Full screen.** In Chrome and Edge, key combinations such as Alt+Tab then
  reach the computer you control. A browser extension can stop that. Firefox
  passes on Esc and some browser keys such as Ctrl+W, but not Alt+Tab.
- **Screenshot.** Saves the picture on the computer you are viewing from. It
  saves nothing while there is no picture.
- **Names for the computers.** Shown on the switch buttons and the KVM's own
  display. You set them in Screen & input.
- **Your own shortcuts.** Up to 30 key combinations, listed first in the Keys
  menu (Screen & input).
- **Keyboard layout.** US or UK English for pasted text (Screen & input). The
  on-screen keyboard uses it too.
- **Video quality.** Four levels, 1.5 to 10 Mbit/s at 1080p60 (Screen & input).
- **Smooth video at 2560x1440 and 3840x2160.** The video keeps the frame rate
  of the input: 60 pictures a second at 2560x1440 and 30 at 3840x2160 on the
  GL-RM4PE we measured. A browser may still lose a few packets when much of the
  picture changes at once.
- **Browser settings.** Scroll direction and speed, the local mouse pointer,
  and live figures for bitrate, frame rate, lost packets and delay. They are
  saved in the browser only.
- **Relative mouse.** For a BIOS screen or a game whose pointer doesn't follow
  yours. It is a choice per computer, off by default. Click the picture to use
  the mouse and press Esc to get your own pointer back. While it is on for any
  computer, all of them see a second mouse. It was not tested in a BIOS yet.
- **Keep the computer awake.** After 50 seconds without input the pointer moves
  slightly and back. It is a choice per computer, off by default, and works for
  the selected computer only. It also stops the screen from locking.
- **Wake-on-LAN.** Save one MAC address per computer to get a Wake button for
  the selected one. The packet goes to the KVM's own network only. It was not
  tested with a sleeping computer yet.

## Phones and tablets

- **Typing sideways.** While you type on a device held sideways, the page's own
  buttons make way for the picture.
- **Touch.** Tap to click, double tap, hold for a right click or a drag, two
  fingers to scroll, pinch to zoom. The picture can also work as a touchpad.
- **Keyboard.** The Keyboard button opens the device's own keyboard, with a bar
  for Esc, Tab, Ctrl, Alt, the Windows key, the arrows and F1 to F12. A
  keyboard drawn by the page is one tap away. It has the labels of the saved
  layout.
- **Small screens.** The buttons fit in one row. On iPhones the picture fills
  the page, because Safari there has no full screen for pages.

## Typing and pasting

- **Switching stops a paste.** Text that is still being typed is cancelled and
  all keys are released before the switch moves.
- **No input during a switch.** Pastes and key combinations sent while the
  computer is changed are refused.
- **Fresh start.** The paste box and the other fields are empty after each
  login.
- **Paste box.** You can move it, and use the screen and the switch while it is
  open. Curly quotes, dashes and special spaces are typed as plain characters
  if the layout doesn't have them.

## Front display (GL-RM4PE)

- **Switch by touch.** The first touch shows the four computers, and a tap on
  one switches to it. It is off by default (System, Front display).
- **PIN lock.** You set it in System, PIN lock. While the KVM is
  locked, its button and display can't switch computers, and the keyboard, mouse
  and monitor plugged into it are off. The right PIN also opens the
  list of computers, and the list has a Lock box.
- **Web password.** Setting, changing or removing the PIN needs the web password
  (and a code if two-factor login is on), and then the PIN on the display.
- **Mixed digits.** The number pad can use a new order each time, so marks on
  the screen don't give the PIN away (System, Front display).
- **Time.** You can set how long the computers stay on the display.

## Switching

- **No old picture.** If the selected computer sends no picture, the page says
  why. It no longer shows the last picture of the computer before.
- **Speed.** A switch takes 3.4 to 3.9 seconds on the GL-RM4PE we measured.
  Nearly all of that is the wait for the HDMI signal.
- **Timing in the log.** Each switch logs how long its steps took.

## System

- **Restart.** A button in System restarts the KVM and keeps the settings. It
  is refused while an update is being installed or tested.
- **Keys in full screen.** Move the pointer to the top edge for a bar with Keys
  and Exit full screen.

## Known limits

- Wake-on-LAN was not tested with a sleeping computer.
- The relative mouse was not tested in a BIOS.
- None of this was tested with a monitor, keyboard and mouse plugged into the
  KVM itself.
