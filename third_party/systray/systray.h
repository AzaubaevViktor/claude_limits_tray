#include "stdbool.h"

extern void systray_ready();
extern void systray_on_exit();
extern void systray_menu_item_selected(int menu_id);
void registerSystray(void);
int nativeLoop(void);

void setIcon(const char* iconBytes, int length, bool template);
void setIconHeight(double h);
void showSparkOverlay(const char* iconBytes, int length, double width, double height);
void hideSparkOverlay(void);
double mainScreenHeight(void);
bool isDarkMode(void);
void setMenuItemIcon(const char* iconBytes, int length, int menuId, bool template);
void setMenuItemIconSize(const char* iconBytes, int length, int menuId, double width, double height, bool template);
void setMenuItemImageView(const char* iconBytes, int length, int menuId, double width, double height);
double menuImageViewWidth(void);
void setMenuItemImageTips(char* spec, int menuId, double width, double height);
void setTitle(char* title);
void setTooltip(char* tooltip);
void add_or_update_menu_item(int menuId, int parentMenuId, char* title, char* tooltip, short disabled, short checked, short isCheckable);
void add_separator(int menuId);
void hide_menu_item(int menuId);
void show_menu_item(int menuId);
void quit();
