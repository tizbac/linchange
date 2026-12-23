import QtQuick 2.0;
import calamares.slideshow 1.0;

Presentation
{
    id: presentation

    Timer {
        interval: 20000
        repeat: true
        onTriggered: presentation.goToNextSlide()
    }

    Slide {
        Image {
            id: welcome
            source: "welcome.png"
            width: 640; height: 300
            fillMode: Image.PreserveAspectFit
            anchors.centerIn: parent
        }
        Text {
            anchors.horizontalCenter: welcome.horizontalCenter
            anchors.top: welcome.bottom
            anchors.topMargin: 18
            width: 640
            horizontalAlignment: Text.Center
            wrapMode: Text.WordWrap
            color: "#cbd5e1"
            text: qsTr("This installs Debian and the linchange mail/groupware server.\n" +
                       "The linchange setup wizard runs automatically after the first boot.")
        }
    }
}
