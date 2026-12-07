# Testing ROS Optimizer on a clanmate's PC

Takes about 10 minutes. Best on a PC that is different from yours (weaker laptop, built-in graphics only, desktop, on Wi-Fi or cable).

1. **Install**: download the [latest zip](https://github.com/JhnPUL/RROptimizer/raw/main/releases/ROS-Optimizer-2.7.3.zip), unzip, run the Setup, choose **Yes**. If Windows warns: More info > Run anyway.
2. **Self-check**: open the **SYSTEM** tab > **RUN SELF-CHECK**. Note anything orange or red.
3. **Boost**: press **OPTIMIZE**. Check the LOG (top right) for red lines.
4. **Launcher** tab (ROS Reborn only): check the device tier (High-end / Mid-range / Low-end) looks right for that PC.
5. **Play one match** with the overlay on (`Ctrl+Shift+H`) - does it show? Does the game feel the same or better?
6. After the match: **REPORTS** tab - is the match there?
7. **Export report**: SYSTEM > **EXPORT REPORT**. A `ROS-Optimizer-report-<date>.txt` appears on the desktop.
8. Send GARU: the report file + a screenshot of anything that looked wrong.

If something breaks: Settings > **Undo all tweaks** puts every Windows setting back. The log is in `%LOCALAPPDATA%\ROS-Optimizer\logs`.
